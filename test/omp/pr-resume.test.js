import assert from "node:assert/strict"
import { access, mkdir, readFile, unlink, utimes, writeFile } from "node:fs/promises"
import path from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"

import { createTransport, writePrivateJson } from "../../linux/transport.js"
import { registerOmpiCommand } from "../../omp/command.js"
import instanceControl from "../../omp/index.js"
import { registerPRResumeControl } from "../../omp/pr-resume-control.js"
import { createRequest, getScope, PROTOCOL_VERSION } from "../../protocol/index.js"
import { createFixture } from "./command-fixture.js"
import { createEventBus, createExtensionApi } from "./lifecycle-fixture.js"

const URL = "https://github.com/owner/repo/pull/111"
const TIME = "2026-11-01T14:00:00.000Z"
const COMMAND = `resume ${URL}`

async function writeJournal(directory, sessionId, cwd, { createdPullRequest = false } = {}) {
  const sessionFile = path.join(directory, `2026-11-01T14-00-00-000Z_${sessionId}.jsonl`)
  const header = {
    type: "session",
    version: 3,
    id: sessionId,
    cwd,
    timestamp: TIME,
  }
  const assistant = {
    type: "message",
    id: `${sessionId}-assistant`,
    parentId: null,
    timestamp: TIME,
    message: {
      role: "assistant",
      content: [],
    },
  }
  const journal = [header, assistant]
  if (createdPullRequest) {
    assistant.message.content.push({
      type: "toolCall",
      name: "bash",
      id: "create-pr",
      arguments: {
        command: "gh pr create --title 'Resume the PR' --body 'Original work'",
      },
    })
    journal.push({
      type: "message",
      id: `${sessionId}-result`,
      parentId: assistant.id,
      timestamp: TIME,
      message: {
        role: "toolResult",
        toolName: "bash",
        toolCallId: "create-pr",
        isError: false,
        content: [
          {
            type: "text",
            text: URL,
          },
        ],
      },
    })
  }
  const leaf = journal.at(-1)
  const transcript = `${journal.map((entry) => JSON.stringify(entry)).join("\n")}\n`
  await writeFile(sessionFile, transcript, {
    mode: 0o600,
  })
  return {
    sessionId,
    sessionFile,
    header,
    leaf,
    transcript,
  }
}

async function createResumeFixture(
  t,
  { freshStart = false, startupEntries = [], sourceCreatedPullRequest = false, targetCwd } = {}
) {
  const fixture = await createFixture()
  t.after(fixture.close)
  const { cwd } = fixture
  const scope = getScope({ cwd })
  const directory = path.join(scope.agentDir, "sessions", "--worktree")
  await mkdir(directory, {
    mode: 0o700,
    recursive: true,
  })
  const source = await writeJournal(directory, "conversation-source", cwd, {
    createdPullRequest: sourceCreatedPullRequest,
  })
  const target = await writeJournal(directory, "conversation-target", targetCwd ?? cwd, {
    createdPullRequest: true,
  })
  if (freshStart) {
    await unlink(source.sessionFile)
  }
  const records = []
  const notifications = []
  const switches = []
  const entries = []
  const picks = []
  const confirms = []
  const ownLeases = new Map()
  const otherLeases = new Set()
  const unknownLeases = new Set()
  const sessions = new Map([
    [source.sessionFile, source],
    [target.sessionFile, target],
  ])
  let active = source
  let command
  let editorText = ""

  class SessionManager {
    getSessionId() {
      return active.sessionId
    }

    getSessionFile() {
      return active.sessionFile
    }

    getCwd() {
      return active.header.cwd
    }

    getRecordedCwd() {
      return active.header.cwd
    }

    getHeader() {
      return active.header
    }

    isSessionOnDisk() {
      return !freshStart || active !== source
    }

    getEntries() {
      return this.isSessionOnDisk() ? [active.leaf] : startupEntries
    }

    getLeafId() {
      return active.leaf.id
    }
  }

  class FileSessionStorage {
    claimSession(sessionId, file) {
      if (otherLeases.has(sessionId) || sessions.get(file)?.sessionId !== sessionId) {
        return null
      }

      ownLeases.set(sessionId, (ownLeases.get(sessionId) ?? 0) + 1)
      return () => {
        const remaining = ownLeases.get(sessionId) - 1
        if (remaining > 0) {
          ownLeases.set(sessionId, remaining)
        } else {
          ownLeases.delete(sessionId)
        }
      }
    }

    isSessionOwnedElsewhere(file) {
      return otherLeases.has(sessions.get(file)?.sessionId)
    }
  }

  const ctx = {
    cwd,
    agent: {
      kind: "main",
    },
    mode: "tui",
    sessionManager: new SessionManager(),
    isIdle: () => true,
    hasPendingMessages: () => false,
    getAsyncJobSnapshot: () => null,
    async switchSession(sessionFile) {
      const session = sessions.get(sessionFile)
      assert.equal(ownLeases.has(active.sessionId), !freshStart)
      assert.equal(ownLeases.has(session.sessionId), true)
      switches.push(sessionFile)
      active = session
      return {
        cancelled: false,
      }
    },
    ui: {
      getEditorText: () => editorText,
      setEditorText(text) {
        editorText = text
      },
      async select(title, choices) {
        picks.push([title, choices])
        return choices[0]
      },
      async confirm(title, description) {
        confirms.push([title, description])
        return true
      },
      notify(message, type) {
        notifications.push([message, type])
      },
    },
  }
  const runtime = {
    ctx,
    instanceId: "d".repeat(32),
    transport: {
      readRecords: async () => records,
    },
    launchOrigin: {
      sessionId: source.sessionId,
      sessionFile: source.sessionFile,
      cwd,
    },
    launch: {
      pid: process.ppid,
      scope,
      directory: fixture.root,
      token: "e".repeat(32),
      ...(freshStart
        ? {
            prResume: {
              url: URL,
              cwd,
            },
          }
        : {}),
    },
  }
  const pi = {
    pi: {
      FileSessionStorage,
      SessionManager,
      KeybindingsManager: {
        inMemory: () => ({}),
      },
      probeSessionLeases(ids) {
        return {
          held: ids.filter((id) => ownLeases.has(id) || otherLeases.has(id)),
          unknown: ids.filter((id) => unknownLeases.has(id)),
        }
      },
      async readSessionHeaderId(file) {
        const data = await readFile(file, "utf8")
        return JSON.parse(data.split("\n")[0]).id
      },
    },
    registerCommand(_name, registered) {
      command = registered
    },
    appendEntry(customType) {
      entries.push([active.sessionId, customType])
      new FileSessionStorage().claimSession(active.sessionId, active.sessionFile)
    },
  }
  const getRuntime = () => runtime
  const prResume = registerPRResumeControl(pi, getRuntime)
  registerOmpiCommand(pi, {
    getRuntime,
    runPRResume: prResume.run,
  })

  return {
    pi,
    ctx,
    command,
    prResume,
    runtime,
    records,
    source,
    target,
    switches,
    entries,
    notifications,
    picks,
    confirms,
    ownLeases,
    otherLeases,
    unknownLeases,
    resultPath: path.join(fixture.root, "pr-resume-result.json"),
    async addCandidate(id) {
      const session = await writeJournal(directory, id, cwd, {
        createdPullRequest: true,
      })
      sessions.set(session.sessionFile, session)
      return session
    },
  }
}

test("when slash resumes one of two conversations with PR creation evidence, it opens the selected original and keeps its lease", async (t) => {
  // Arrange
  const fixture = await createResumeFixture(t)
  const { command, ctx, source, target } = fixture
  const extra = await fixture.addCandidate("different-original")
  const olderActivity = new Date(TIME)
  const newerActivity = new Date("2026-11-01T15:00:00.000Z")
  await utimes(target.sessionFile, olderActivity, olderActivity)
  await utimes(extra.sessionFile, newerActivity, newerActivity)
  const pick = ctx.ui.select
  ctx.ui.select = async (title, choices) => {
    await pick(title, choices)
    return choices.find((choice) => choice.includes(target.sessionId.slice(-8)))
  }

  // Act
  await command.handler(COMMAND, ctx)

  // Assert
  assert.equal(fixture.picks[0][0], "Choose a PR conversation to resume")
  const [, choices] = fixture.picks[0]
  assert.equal(choices.length, 2)
  assert.ok(choices[0].includes(extra.sessionId.slice(-8)))
  assert.equal(fixture.confirms[0][0], "Resume the original PR conversation?")
  assert.equal(ctx.sessionManager.getSessionId(), target.sessionId)
  assert.equal(ctx.sessionManager.getSessionFile(), target.sessionFile)
  assert.deepEqual(fixture.switches, [target.sessionFile])
  assert.deepEqual(fixture.entries, [[target.sessionId, "ompi-pr-resume"]])
  assert.deepEqual([...fixture.ownLeases], [[target.sessionId, 1]])
  assert.equal(fixture.runtime.resumingPR, false)
  assert.equal(await readFile(source.sessionFile, "utf8"), source.transcript)
  assert.deepEqual(fixture.notifications, [
    ["Resumed the original PR conversation in this terminal.", "info"],
  ])
})

test("when one conversation has PR creation evidence, cancelling selection does not confirm or switch", async (t) => {
  // Arrange
  const { command, ctx, source, switches, confirms, notifications } = await createResumeFixture(t)
  ctx.ui.select = async () => undefined

  // Act
  await command.handler(COMMAND, ctx)

  // Assert
  assert.equal(ctx.sessionManager.getSessionId(), source.sessionId)
  assert.deepEqual(confirms, [])
  assert.deepEqual(switches, [])
  assert.deepEqual(notifications, [["PR resume cancelled.", "info"]])
})

test("when the PR conversation is already active here, slash does not write or acquire another lease", async (t) => {
  // Arrange
  const { command, ctx, source, switches, confirms, entries, notifications } =
    await createResumeFixture(t, {
      sourceCreatedPullRequest: true,
    })
  ctx.ui.select = async (_title, choices) => {
    return choices.find((choice) => choice.includes(source.sessionId.slice(-8)))
  }

  // Act
  await command.handler(COMMAND, ctx)

  // Assert
  assert.deepEqual(confirms, [])
  assert.deepEqual(switches, [])
  assert.deepEqual(entries, [])
  assert.deepEqual(notifications, [
    ["This PR conversation is already active in this terminal.", "info"],
  ])
})

test("when the target disappears during confirmation, slash keeps the current session", async (t) => {
  // Arrange
  const { command, ctx, source, target, switches, ownLeases, notifications } =
    await createResumeFixture(t)
  ctx.ui.confirm = async () => {
    await unlink(target.sessionFile)
    return true
  }

  // Act
  await command.handler(COMMAND, ctx)

  // Assert
  assert.equal(ctx.sessionManager.getSessionId(), source.sessionId)
  assert.deepEqual(switches, [])
  assert.equal(ownLeases.size, 0)
  assert.match(notifications[0][0], /selected PR conversation changed or disappeared/)
  assert.equal(notifications[0][1], "error")
})

test("when the host reports a switch but stays on the source, slash does not claim success", async (t) => {
  // Arrange
  const { command, ctx, source, notifications, ownLeases, entries } = await createResumeFixture(t)
  ctx.switchSession = async () => ({
    cancelled: false,
  })

  // Act
  await command.handler(COMMAND, ctx)

  // Assert
  assert.equal(ctx.sessionManager.getSessionId(), source.sessionId)
  assert.deepEqual(entries, [])
  assert.equal(ownLeases.size, 0)
  assert.match(notifications[0][0], /OMP did not confirm the selected original PR conversation/)
  assert.equal(notifications[0][1], "error")
})

test("when source work becomes pending during confirmation, slash refuses to interrupt it", async (t) => {
  // Arrange
  const { command, ctx, source, switches, notifications } = await createResumeFixture(t)
  ctx.ui.confirm = async () => {
    ctx.hasPendingMessages = () => true
    return true
  }

  // Act
  await command.handler(COMMAND, ctx)

  // Assert
  assert.equal(ctx.sessionManager.getSessionId(), source.sessionId)
  assert.deepEqual(switches, [])
  assert.match(notifications[0][0], /busy or has pending work/)
  assert.equal(notifications[0][1], "error")
})

test("when an ordinary OMP process owns the target lease, slash redirects to its terminal", async (t) => {
  // Arrange
  const fixture = await createResumeFixture(t)
  fixture.otherLeases.add(fixture.target.sessionId)

  // Act
  await fixture.command.handler(COMMAND, fixture.ctx)

  // Assert
  assert.deepEqual(fixture.confirms, [])
  assert.deepEqual(fixture.switches, [])
  assert.match(fixture.notifications[0][0], /open in another OMP process/)
  assert.equal(fixture.notifications[0][1], "error")
})

test("when a managed restart is pending for the target, slash refuses an unleased target", async (t) => {
  // Arrange
  const fixture = await createResumeFixture(t)
  fixture.records.push({
    instanceId: "a".repeat(32),
    pid: process.pid,
    state: "restart-requested",
    sessionId: fixture.target.sessionId,
    sessionFile: fixture.target.sessionFile,
  })

  // Act
  await fixture.command.handler(COMMAND, fixture.ctx)

  // Assert
  assert.deepEqual(fixture.confirms, [])
  assert.deepEqual(fixture.switches, [])
  assert.match(fixture.notifications[0][0], /active or restarting ompi owner/)
  assert.equal(fixture.notifications[0][1], "error")
})

test("when PR creation was recorded in another directory, slash offers no candidates", async (t) => {
  // Arrange
  const fixture = await createResumeFixture(t, {
    targetCwd: "/another-project",
  })

  // Act
  await fixture.command.handler(COMMAND, fixture.ctx)

  // Assert
  assert.deepEqual(fixture.switches, [])
  assert.deepEqual(fixture.confirms, [])
  assert.deepEqual(fixture.picks, [])
  assert.match(
    fixture.notifications[0][0],
    /No saved conversation that created this PR.*\/resume picker/
  )
  assert.equal(fixture.notifications[0][1], "info")
})

test("when slash resume is given an issue URL or a profile override, it reports usage", async (t) => {
  // Arrange
  const { command, ctx, switches, notifications } = await createResumeFixture(t)

  // Act
  await command.handler("resume https://github.com/owner/repo/issues/111", ctx)
  await command.handler(`${COMMAND} --profile other`, ctx)
  await command.handler(`resume -- ${URL}`, ctx)

  // Assert
  assert.deepEqual(switches, [])
  assert.equal(notifications.length, 3)
  for (const [message, type] of notifications) {
    assert.match(message, /^Usage: \/ompi resume /)
    assert.equal(type, "error")
  }
})

test("when requesting slash resume help, it describes the guarded operation without opening a chooser", async (t) => {
  // Arrange
  const { command, ctx, notifications, picks } = await createResumeFixture(t)

  // Act
  await command.handler("help resume", ctx)
  await command.handler("resume --help", ctx)

  // Assert
  assert.deepEqual(picks, [])
  assert.equal(notifications.length, 2)
  assert.equal(notifications[0][1], "info")
  assert.match(
    notifications[0][0],
    /^Usage: \/ompi resume https:\/\/github.com\/OWNER\/REPO\/pull\/N/
  )
  assert.deepEqual(notifications[1], notifications[0])
})

test("when completing slash resume, only the root command and its help option are suggested", async (t) => {
  // Arrange
  const { command } = await createResumeFixture(t)
  const cases = [
    ["resu", ["resume"]],
    ["help resu", ["help resume"]],
    ["resume --", ["resume --help"]],
    ["resume ", []],
    [`${COMMAND} --`, []],
  ]

  // Act
  const actual = cases.map(([input]) =>
    command.getArgumentCompletions(input).map(({ value }) => value)
  )

  // Assert
  assert.deepEqual(
    actual,
    cases.map(([, expected]) => expected)
  )
})

test("when OMP starts for shell PR resume, prefill alone never opens the original", async (t) => {
  // Arrange
  const {
    command,
    prResume,
    runtime,
    ctx,
    picks,
    confirms,
    switches,
    source,
    target,
    ownLeases,
    resultPath,
  } = await createResumeFixture(t, {
    freshStart: true,
  })

  // Act
  await prResume.prepareLaunch(runtime, ctx, runtime.launch.scope)

  // Assert
  assert.equal(ctx.ui.getEditorText(), `/ompi ${COMMAND}`)
  assert.deepEqual(picks, [])
  assert.deepEqual(confirms, [])
  assert.deepEqual(switches, [])
  assert.equal(ownLeases.size, 0)
  await assert.rejects(access(resultPath), {
    code: "ENOENT",
  })

  const submittedCommand = ctx.ui.getEditorText().slice("/ompi ".length)
  ctx.ui.setEditorText("")
  await command.handler(submittedCommand, ctx)

  assert.equal(confirms.length, 1)
  assert.deepEqual(switches, [target.sessionFile])
  assert.deepEqual([...ownLeases], [[target.sessionId, 1]])
  await assert.rejects(access(source.sessionFile), {
    code: "ENOENT",
  })
  assert.deepEqual(JSON.parse(await readFile(resultPath, "utf8")), {
    version: PROTOCOL_VERSION,
    token: runtime.launch.token,
    status: "resumed",
    message: "Resumed the original PR conversation in this terminal.",
  })

  await prResume.prepareLaunch(runtime, ctx, runtime.launch.scope)
  assert.equal(ctx.ui.getEditorText(), "")
})

test("when a wrapper restart is refused, the prepared shell draft still opens the PR picker", async (t) => {
  // Arrange
  const fixture = await createResumeFixture(t, {
    freshStart: true,
    startupEntries: [
      {
        type: "model_change",
      },
      {
        type: "thinking_level_change",
      },
      {
        type: "custom",
        customType: "session_activation",
      },
    ],
  })
  const { ctx, runtime, target, picks, confirms, switches } = fixture
  const { launch } = runtime
  await writePrivateJson(path.join(launch.directory, "launch.json"), {
    ...launch,
    version: PROTOCOL_VERSION,
    extensionPath: fileURLToPath(import.meta.resolve("../../omp/index.js")),
    builtinFlags: [],
    canRestartWrapper: true,
  })
  const handlers = new Map()
  const { api } = createExtensionApi(createEventBus(), handlers)
  let command
  const environment = process.env
  process.env = {
    ...environment,
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launch.directory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: launch.token,
  }
  try {
    await instanceControl({
      ...api,
      ...fixture.pi,
      registerCommand(_name, registered) {
        command = registered
      },
    })
  } finally {
    process.env = environment
  }
  ctx.ui.setStatus = () => {}
  ctx.shutdown = () => assert.fail("A refused restart must not shut down OMP")
  await handlers.get("session_start")({}, ctx)
  try {
    const draft = ctx.ui.getEditorText()
    assert.equal(draft, `/ompi ${COMMAND}`)
    const transport = await createTransport(launch.scope)
    const [record] = await transport.readRecords()

    // Act
    const restart = await transport.request(
      record,
      createRequest(record.instanceId, "restart-wrapper")
    )
    assert.equal(restart.error.code, "NATIVE_TARGET_UNAVAILABLE")
    assert.equal(ctx.ui.getEditorText(), draft)
    ctx.ui.setEditorText("")
    await command.handler(draft.slice("/ompi ".length), ctx)

    // Assert
    assert.equal(picks[0]?.[0], "Choose a PR conversation to resume")
    assert.equal(confirms[0]?.[0], "Resume the original PR conversation?")
    assert.deepEqual(switches, [target.sessionFile])
  } finally {
    await handlers.get("session_shutdown")({}, ctx)
  }
})

test("when the prepared shell draft is submitted from a different conversation, it refuses before selection", async (t) => {
  // Arrange
  const { command, prResume, runtime, ctx, picks, switches, resultPath } =
    await createResumeFixture(t, {
      freshStart: true,
    })
  await prResume.prepareLaunch(runtime, ctx, runtime.launch.scope)
  const draft = ctx.ui.getEditorText()
  ctx.sessionManager.getSessionId = () => "different-conversation"

  // Act
  ctx.ui.setEditorText("")
  await command.handler(draft.slice("/ompi ".length), ctx)

  // Assert
  assert.deepEqual(picks, [])
  assert.deepEqual(switches, [])
  const result = JSON.parse(await readFile(resultPath, "utf8"))
  assert.equal(result.status, "refused")
  assert.equal(
    result.message,
    "Shell PR resume can only switch the fresh conversation that opened here."
  )
})

for (const [label, entry] of [
  [
    "an extension entry",
    {
      type: "custom",
      customType: "extension-state",
    },
  ],
  [
    "an activation with data",
    {
      type: "custom",
      customType: "session_activation",
      data: 1,
    },
  ],
  [
    "a custom message",
    {
      type: "custom_message",
      customType: "session_activation",
    },
  ],
  [
    "a conversation message",
    {
      type: "message",
      message: {
        role: "user",
        content: "Keep this work",
      },
    },
  ],
]) {
  test(`when a new session contains ${label}, shell PR resume leaves the editor empty`, async (t) => {
    const { prResume, runtime, ctx, resultPath } = await createResumeFixture(t, {
      freshStart: true,
      startupEntries: [entry],
    })

    await prResume.prepareLaunch(runtime, ctx, runtime.launch.scope)

    assert.equal(ctx.ui.getEditorText(), "")
    const result = JSON.parse(await readFile(resultPath, "utf8"))
    assert.equal(result.status, "refused")
    assert.equal(result.message, "Shell PR resume requires a fresh local OMP conversation.")
  })
}

test("when the source is already on disk, an activation marker does not qualify it for shell PR resume", async (t) => {
  const { prResume, runtime, ctx, resultPath } = await createResumeFixture(t)
  runtime.launch.prResume = {
    url: URL,
    cwd: ctx.cwd,
  }
  ctx.sessionManager.getEntries = () => [
    {
      type: "custom",
      customType: "session_activation",
    },
  ]

  await prResume.prepareLaunch(runtime, ctx, runtime.launch.scope)

  assert.equal(ctx.ui.getEditorText(), "")
  assert.equal(JSON.parse(await readFile(resultPath, "utf8")).status, "refused")
})

test("when OMP's editor holds a draft at startup, shell PR resume leaves it untouched", async (t) => {
  // Arrange
  const { prResume, runtime, ctx, switches, resultPath } = await createResumeFixture(t, {
    freshStart: true,
  })
  ctx.ui.setEditorText("An existing draft")

  // Act
  await prResume.prepareLaunch(runtime, ctx, runtime.launch.scope)

  // Assert
  assert.equal(ctx.ui.getEditorText(), "An existing draft")
  assert.deepEqual(switches, [])
  assert.deepEqual(JSON.parse(await readFile(resultPath, "utf8")), {
    version: PROTOCOL_VERSION,
    token: runtime.launch.token,
    status: "refused",
    message: "Cannot prepare shell PR resume without an empty OMP editor.",
  })
})

test("when OMP started in a different profile, shell resume refuses before showing any candidates", async (t) => {
  // Arrange
  const { prResume, runtime, ctx, picks, resultPath } = await createResumeFixture(t, {
    freshStart: true,
  })

  // Act
  await prResume.prepareLaunch(runtime, ctx, {
    id: "another-profile",
  })

  // Assert
  assert.equal(ctx.ui.getEditorText(), "")
  assert.deepEqual(picks, [])
  assert.equal(JSON.parse(await readFile(resultPath, "utf8")).status, "refused")
})
