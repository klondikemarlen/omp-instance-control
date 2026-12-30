import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { chmod, mkdir, stat, writeFile } from "node:fs/promises"
import path from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"

import { createTransport, writePrivateJson } from "../../linux/transport.js"
import { getScope } from "../../protocol/index.js"

import { createCommand, createContext, createFixture, createSdk } from "./command-fixture.js"

function createEventBus() {
  const listeners = new Map()
  return {
    emit(channel, value) {
      for (const listener of listeners.get(channel) ?? []) {
        listener(value)
      }
    },
    on(channel, listener) {
      let channelListeners = listeners.get(channel)
      if (!channelListeners) {
        channelListeners = new Set()
        listeners.set(channel, channelListeners)
      }
      channelListeners.add(listener)
      return () => channelListeners.delete(listener)
    },
  }
}

test("when listing a selected profile, discovery uses its scope and ctx.cwd", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const defaultScope = getScope({ cwd: ctx.cwd })
    const workScope = getScope({ cwd: ctx.cwd, profile: "work" })
    const defaultId = "1".repeat(32)
    const workId = "2".repeat(32)
    const defaultPeer = await fixture.addPeer(
      defaultScope,
      defaultId,
      path.join(fixture.root, "default-peer")
    )
    await fixture.addPeer(workScope, workId, path.join(fixture.root, "work-peer"), {
      ompVersion: "19.2.1",
      sendContext: {
        version: "2.8.0",
        protocolVersion: 1,
      },
    })
    const offlineId = "6".repeat(32)
    const defaultTransport = await createTransport(defaultScope)
    await defaultTransport.writeRecord({
      ...defaultPeer.record,
      instanceId: offlineId,
      sessionId: `session-${offlineId.slice(0, 8)}`,
    })
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("list", ctx)

    // Assert
    const defaultLines = ui.notifications[0].message.split("\n")
    assert.ok(defaultLines.includes("~/default-peer"))
    assert.ok(defaultLines.includes("  111111111111  running  OMP unknown"))
    assert.ok(defaultLines.includes("  666666666666  unreachable  OMP unknown  socket missing"))
    assert.deepEqual(
      ui.command.getArgumentCompletions("restart 11111111").map((item) => item.value),
      [`restart ${defaultId}`]
    )
    assert.deepEqual(
      ui.command.getArgumentCompletions("restart 66666666").map((item) => item.value),
      [`restart ${offlineId}`]
    )

    // Act
    await ui.command.handler("list --profile work --json", ctx)

    // Assert
    const workRows = JSON.parse(ui.notifications[1].message)
    assert.equal(workRows.length, 1)
    assert.equal(workRows[0].record.instanceId, workId)
    assert.equal(workRows[0].record.scope, workScope.id)
    assert.equal(workRows[0].data.ompVersion, "19.2.1")
    assert.deepEqual(workRows[0].data.sendContext, { version: "2.8.0", protocolVersion: 1 })
    for (const verb of ["send", "steer"]) {
      assert.deepEqual(
        ui.command
          .getArgumentCompletions(`${verb} --profile work 22222222`)
          .map((item) => item.value),
        [`${verb} --profile work ${workId}`]
      )
    }
    assert.deepEqual(
      ui.command
        .getArgumentCompletions("restart --profile work 22222222")
        .map((item) => item.value),
      [`restart --profile work ${workId}`]
    )

    // Act
    await ui.command.handler("list --profile work", ctx)

    // Assert
    assert.ok(
      ui.notifications[2].message.endsWith("~/work-peer\n  222222222222  running  OMP 19.2.1")
    )
    assert.deepEqual(
      ui.command.getArgumentCompletions("restart 11111111").map((item) => item.value),
      [`restart ${defaultId}`]
    )
  } finally {
    await fixture.close()
  }
})

test("when peers share a directory, slash list distinguishes versions and titles without changing send targets", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({
      cwd: ctx.cwd,
    })
    const firstId = "1".repeat(32)
    const secondId = "2".repeat(32)
    const sessionTitle = "Review \u001b[31m\n\u009b"
    const first = await fixture.addPeer(scope, firstId, ctx.cwd, {
      ompVersion: "19.2.0",
      sessionTitle: "Plan next steps",
    })
    const second = await fixture.addPeer(scope, secondId, ctx.cwd, {
      ompVersion: "19.2.1",
      sessionTitle,
    })
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("list", ctx)
    await ui.command.handler("list --json", ctx)

    // Assert
    const lines = ui.notifications[0].message.split("\n")
    assert.equal(lines.filter((line) => line === "~/worktree").length, 1)
    assert.ok(lines.includes("  111111111111  running  OMP 19.2.0  Plan next steps"))
    assert.ok(
      lines.includes("  222222222222  running  OMP 19.2.1  Review \\u001b[31m\\u000a\\u009b")
    )
    const rows = JSON.parse(ui.notifications[1].message)
    const secondRow = rows.find((row) => row.record.instanceId === secondId)
    assert.equal(rows.find((row) => row.record.instanceId === firstId).data.ompVersion, "19.2.0")
    assert.equal(secondRow.data.ompVersion, "19.2.1")
    assert.equal(secondRow.data.sessionTitle, sessionTitle)

    // Act
    await ui.command.handler(`send ${secondId} Please review`, ctx)

    // Assert
    assert.equal(
      first.requests.some((request) => request.action === "send"),
      false
    )
    assert.equal(second.requests.at(-1).action, "send")
    assert.equal(second.requests.at(-1).message.text, "Please review")
  } finally {
    await fixture.close()
  }
})

test("when completing the root command, only the empty prefix omits cleanup and take-over", () => {
  // Arrange
  const { command } = createCommand(createContext(process.cwd()))

  // Act
  const everydayCommands = command.getArgumentCompletions("").map(({ value }) => value)
  const cleanupCommands = command.getArgumentCompletions("c").map(({ value }) => value)
  const takeoverCommands = command.getArgumentCompletions("t").map(({ value }) => value)

  // Assert
  assert.deepEqual(everydayCommands, [
    "help",
    "version",
    "list",
    "restart",
    "send",
    "steer",
    "restore",
    "resume",
    "identity",
    "join",
    "leave",
    "revoke",
  ])
  assert.deepEqual(cleanupCommands, ["cleanup"])
  assert.deepEqual(takeoverCommands, ["take-over"])
})

test("when asking for help, cleanup and take-over remain in completion and usage", async () => {
  // Arrange
  const ctx = createContext(process.cwd())
  const { command, notifications } = createCommand(ctx)

  // Act
  const helpTargets = command.getArgumentCompletions("help ").map(({ value }) => value)
  await command.handler("help", ctx)

  // Assert
  assert.deepEqual(helpTargets, [
    "help list",
    "help restart",
    "help send",
    "help steer",
    "help cleanup",
    "help restore",
    "help resume",
    "help take-over",
    "help identity",
    "help join",
    "help leave",
    "help revoke",
  ])
  assert.match(notifications[0].message, /^cleanup\s+Remove safely confirmed stale registrations/m)
  assert.match(notifications[0].message, /^take-over\s+Prepare a plain-OMP session/m)
  assert.doesNotMatch(notifications[0].message, /^work\s/m)
})

test("when invoking a retired work command, slash rejects it instead of dispatching it", async () => {
  // Arrange
  const ctx = createContext(process.cwd())
  const { command, notifications } = createCommand(ctx)

  // Act
  await command.handler("work list", ctx)
  await command.handler("work resume https://github.com/owner/project/pull/17", ctx)

  // Assert
  assert.deepEqual(
    notifications.map(({ level }) => level),
    ["error", "error"]
  )

  for (const { message } of notifications) {
    assert.equal(message, "Usage: /ompi COMMAND; use /ompi help.")
  }
})

test("when completion reaches consumed or conflicting choices, only valid next options remain", () => {
  // Arrange
  const { command } = createCommand(createContext(process.cwd()))
  const cases = [
    ["restart ", ["restart now", "restart all"]],
    ["restart n", ["restart now"]],
    ["restart all ", ["restart all now"]],
    ["restart a1 n", ["restart a1 now"]],
    ["restart now ", []],
    ["restart all now ", []],
    ["restart all --json=true --", ["restart all --json=true --profile"]],
    ["restart all -- ", []],
    ["restore checkpoint --history", []],
    ["restore checkpoint --from=", []],
    [
      "restore list --from=" + "a".repeat(32) + " --",
      [
        "restore list --from=" + "a".repeat(32) + " --json",
        "restore list --from=" + "a".repeat(32) + " --profile",
      ],
    ],
    ["restore checkpoint -- ", []],
  ]

  // Act
  const candidates = cases.map(([input]) =>
    command.getArgumentCompletions(input).map(({ value }) => value)
  )

  // Assert
  assert.deepEqual(
    candidates,
    cases.map(([, expected]) => expected)
  )
})

test("when sending or steering, slash commands preserve raw option-like and multiline message text", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const id = "d".repeat(32)
    const { requests } = await fixture.addPeer(getScope({ cwd: fixture.cwd }), id)
    const ctx = createContext(fixture.cwd)
    const ui = createCommand(ctx)

    // Act / Assert
    for (const [verb, delivery] of [
      ["send", "followUp"],
      ["steer", "steer"],
    ]) {
      await ui.command.handler(`${verb} --json ${id} --json\n雪 --profile --steer`, ctx)
      assert.equal(requests.at(-1).message.text, "--json\n雪 --profile --steer")
      assert.equal(requests.at(-1).message.delivery, delivery)
    }
  } finally {
    await fixture.close()
  }
})

test("when completing send verbs, options and scoped IDs stop at the message position", async () => {
  // Arrange
  const { command } = createCommand(createContext(process.cwd()))

  // Act / Assert
  for (const verb of ["send", "steer"]) {
    assert.deepEqual(command.getArgumentCompletions(`${verb} --`), [
      { value: `${verb} --profile`, label: "--profile" },
      { value: `${verb} --json`, label: "--json" },
    ])
    assert.deepEqual(
      command.getArgumentCompletions(`${verb} aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --`),
      []
    )
  }
})

test("when --steer appears before the target, send rejects the removed option", async () => {
  // Arrange
  const ctx = createContext(process.cwd())
  const ui = createCommand(ctx)

  // Act
  await ui.command.handler("send --steer " + "d".repeat(32) + " message", ctx)

  // Assert
  assert.match(ui.notifications.at(-1).message, /Invalid options for \/ompi send/)
})

test("when completing a profile value, candidates stay within the active configuration root", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    process.env.OMP_PROFILE = "active"
    const profiles = path.join(fixture.root, "config", "profiles")
    await mkdir(path.join(profiles, "work"), { recursive: true })
    await mkdir(path.join(profiles, "invalid name"))
    await writeFile(path.join(profiles, "not-a-profile"), "")
    await mkdir(path.join(fixture.root, "other-config", "profiles", "private"), { recursive: true })
    const ctx = createContext(fixture.cwd)
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("list", ctx)
    const candidates = ui.command.getArgumentCompletions("list --profile ")

    // Assert
    assert.deepEqual(
      candidates.map((item) => item.value),
      ["list --profile active", "list --profile default", "list --profile work"]
    )
  } finally {
    await fixture.close()
  }
})

test("when a profile value is inline, completion preserves its command and option prefix", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    await mkdir(path.join(fixture.root, "config", "profiles", "work"), { recursive: true })
    const ctx = createContext(fixture.cwd)
    const ui = createCommand(ctx)
    await ui.command.handler("list", ctx)

    // Act
    const candidates = ui.command.getArgumentCompletions("restart --json --profile=wo")

    // Assert
    assert.deepEqual(
      candidates.map((item) => item.value),
      ["restart --json --profile=work"]
    )
  } finally {
    await fixture.close()
  }
})

test("when default listing uses an inline profile, completion fills the profile value", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    await mkdir(path.join(fixture.root, "config", "profiles", "work"), { recursive: true })
    const ctx = createContext(fixture.cwd)
    const ui = createCommand(ctx)
    await ui.command.handler("list", ctx)

    // Act
    const candidates = ui.command.getArgumentCompletions("list --profile=wo")

    // Assert
    assert.deepEqual(
      candidates.map((item) => item.value),
      ["list --profile=work"]
    )
  } finally {
    await fixture.close()
  }
})

test("when no named profiles exist, completion still offers the active and default profiles", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    process.env.OMP_PROFILE = "active"
    const ctx = createContext(fixture.cwd)
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("list", ctx)
    const candidates = ui.command.getArgumentCompletions("list --profile ")

    // Assert
    assert.deepEqual(
      candidates.map((item) => item.value),
      ["list --profile active", "list --profile default"]
    )
  } finally {
    await fixture.close()
  }
})

test("when profile selection is empty or repeated, discovery uses the effective profile", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    process.env.OMP_PROFILE = "active"
    const activeScope = getScope({ cwd: ctx.cwd, profile: "active" })
    const activeId = "8".repeat(32)
    await fixture.addPeer(activeScope, activeId)
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("list --profile= --json", ctx)

    // Assert
    const rows = JSON.parse(ui.notifications[0].message)
    assert.equal(rows.length, 1)
    assert.equal(rows[0].record.instanceId, activeId)
    assert.equal(rows[0].record.scope, activeScope.id)
    assert.deepEqual(
      ui.command
        .getArgumentCompletions("restart --profile=work --profile= 88888888")
        .map((item) => item.value),
      [`restart --profile=work --profile= ${activeId}`]
    )
  } finally {
    await fixture.close()
  }
})

test("when restart targets or legacy selectors are ambiguous, the command rejects", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("restart all --now", ctx)
    await ui.command.handler("restart now all", ctx)
    await ui.command.handler("restart all now now", ctx)
    await ui.command.handler("restart --no-wait", ctx)
    await ui.command.handler(`restart --instance ${"a".repeat(32)}`, ctx)
    await ui.command.handler("restart --all", ctx)
    await ui.command.handler("instances list", ctx)
    await ui.command.handler("list --no-wait", ctx)
    await ui.command.handler("help unknown", ctx)

    // Assert
    assert.equal(ui.notifications.length, 9)
    assert.ok(ui.notifications.every(({ level }) => level === "error"))
  } finally {
    await fixture.close()
  }
})

test("when an explicit peer restarts, slash reports the correlated live replacement", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({ cwd: ctx.cwd })
    const peerId = "9".repeat(32)
    const replacementId = "8".repeat(32)
    const peer = await fixture.addPeer(scope, peerId, ctx.cwd, {
      async onRestart(request) {
        await fixture.addPeer(scope, replacementId, ctx.cwd, {
          lastRestart: {
            operationId: request.requestId,
            previousInstanceId: peerId,
          },
        })
      },
    })
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler(`restart ${peerId} --json`, ctx)

    // Assert
    const rows = JSON.parse(ui.notifications[0].message)
    assert.equal(rows.length, 1)
    assert.equal(rows[0].instanceId, peerId)
    assert.equal(rows[0].status, "restarted")
    assert.equal(rows[0].data.instanceId, replacementId)
    assert.equal(peer.requests.filter((request) => request.action === "restart-wrapper").length, 1)
  } finally {
    await fixture.close()
  }
})

test("when a slash restart prefix is ambiguous, no peer receives a request", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({ cwd: ctx.cwd })
    const first = await fixture.addPeer(scope, "ab".padEnd(32, "1"))
    const second = await fixture.addPeer(scope, "ab".padEnd(32, "2"))
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("restart ab now --json", ctx)

    // Assert
    assert.deepEqual(JSON.parse(ui.notifications[0].message), [
      {
        instanceId: "ab",
        status: "failed",
        errorCode: "AMBIGUOUS_INSTANCE",
        error: "Instance ID prefix matches multiple instances; use a longer ID.",
      },
    ])
    assert.deepEqual(first.requests, [])
    assert.deepEqual(second.requests, [])
  } finally {
    await fixture.close()
  }
})

test("when a broadcast selects this session, restart returns pending without observation", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({ cwd: ctx.cwd })
    const selfId = "3".repeat(32)
    const peerId = "4".repeat(32)
    const self = await fixture.addPeer(scope, selfId)
    const peer = await fixture.addPeer(scope, peerId)
    const ui = createCommand(ctx, {
      runtime: { instanceId: selfId, launch: { scope } },
    })

    // Act
    await ui.command.handler("restart all --json", ctx)

    // Assert
    const rows = JSON.parse(ui.notifications[0].message)
    assert.deepEqual(
      rows.map((row) => [row.instanceId, row.status]).sort(),
      [
        [selfId, "accepted"],
        [peerId, "accepted"],
      ].sort()
    )
    assert.equal(self.requests.filter((request) => request.action === "restart-wrapper").length, 1)
    assert.equal(peer.requests.filter((request) => request.action === "restart-wrapper").length, 1)
  } finally {
    await fixture.close()
  }
})

test("when /ompi restart runs in a managed session, it targets only that instance without waiting", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const defaultScope = getScope({ cwd: ctx.cwd })
    const managedScope = getScope({ cwd: ctx.cwd, profile: "work" })
    const selfId = "a".repeat(32)
    const peerId = "b".repeat(32)
    const self = await fixture.addPeer(managedScope, selfId)
    const peer = await fixture.addPeer(defaultScope, peerId)
    const runtime = {
      instanceId: selfId,
      launch: { scope: managedScope, canRestartWrapper: true },
      transport: await createTransport(managedScope),
    }
    const { command, notifications } = createCommand(ctx, { runtime })

    // Act
    await command.handler("restart", ctx)

    // Assert
    assert.equal(self.requests.length, 1)
    assert.equal(self.requests[0].action, "restart-wrapper")
    assert.equal(self.requests[0].instanceId, selfId)
    assert.deepEqual(peer.requests, [])
    assert.equal(notifications[0].level, "info")
    assert.match(notifications[0].message, /Restart accepted, not complete/)
    assert.match(notifications[0].message, /another terminal in the same profile and configuration/)
    assert.match(notifications[0].message, /ompi control list --json/)
  } finally {
    await fixture.close()
  }
})

test("when slash restart ends in now without a target, it requests emergency restart for self only", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({
      cwd: ctx.cwd,
    })
    const selfId = "a".repeat(32)
    const peer = await fixture.addPeer(scope, "b".repeat(32))
    const selected = await fixture.addPeer(scope, selfId)
    const requests = []
    const appTransport = await createTransport(scope)
    const runtime = {
      instanceId: selfId,
      launch: {
        scope,
        canRestartWrapper: true,
      },
      transport: {
        readRecords: appTransport.readRecords,
        async request(record, request) {
          requests.push([record.instanceId, request.action])
          return {
            ok: true,
            data: {
              state: "accepted",
              operationId: request.requestId,
            },
          }
        },
      },
    }
    const ui = createCommand(ctx, {
      runtime,
    })

    // Act
    await ui.command.handler("restart now", ctx)

    // Assert
    assert.deepEqual(requests, [[selected.record.instanceId, "restart-now"]])
    assert.deepEqual(peer.requests, [])
    assert.match(ui.notifications[0].message, /Emergency restart accepted, not complete/)
    assert.match(ui.notifications[0].message, /Unsaved work may be lost/)
  } finally {
    await fixture.close()
  }
})

test("when refreshing restart candidates, slash discovers registered IDs without a status probe", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({
      cwd: ctx.cwd,
    })
    const peerId = "906e493e".padEnd(32, "a")
    const peer = await fixture.addPeer(scope, peerId)
    const ui = createCommand(ctx)

    // Act
    await ui.refreshCompletions(ctx)
    const candidates = ui.command.getArgumentCompletions("restart 906e493e")

    // Assert
    assert.deepEqual(
      candidates.map(({ value }) => value),
      [`restart ${peerId}`]
    )
    assert.deepEqual(peer.requests, [])
  } finally {
    await fixture.close()
  }
})

test("when a scoped prefix selects this session, restart returns acceptance without observation", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const defaultScope = getScope({ cwd: ctx.cwd })
    const selectedScope = getScope({ cwd: ctx.cwd, profile: "work" })
    const selfId = "906e493e".padEnd(32, "a")
    const self = await fixture.addPeer(selectedScope, selfId)
    const otherProfilePeer = await fixture.addPeer(defaultScope, selfId)
    const ui = createCommand(ctx, {
      runtime: { instanceId: selfId, launch: { scope: selectedScope } },
    })

    // Act
    await ui.command.handler("restart 906e493e --profile work --json", ctx)

    // Assert
    const rows = JSON.parse(ui.notifications[0].message)
    assert.equal(rows[0].instanceId, selfId)
    assert.equal(rows[0].status, "accepted")
    assert.equal(self.requests[0].instanceId, selfId)
    assert.match(ui.notifications[1].message, /Restart accepted, not complete/)
    assert.match(ui.notifications[1].message, /ompi control list --json/)
    assert.equal(self.requests[0].action, "restart-wrapper")
    assert.deepEqual(otherProfilePeer.requests, [])
  } finally {
    await fixture.close()
  }
})

test("when /ompi restart is unwrapped or uses an old launcher, it refuses without shutdown", async () => {
  // Arrange
  const ctx = createContext(process.cwd())
  let shutdowns = 0
  ctx.shutdown = () => {
    shutdowns += 1
  }
  const unwrapped = createCommand(ctx)
  // Act
  await unwrapped.command.handler("restart", ctx)

  const oldLauncher = createCommand(ctx, {
    runtime: {
      instanceId: "c".repeat(32),
      launch: {},
      transport: {
        readRecords() {
          assert.fail("must refuse before resolving or requesting a target")
        },
      },
    },
  })
  await oldLauncher.command.handler("restart", ctx)

  // Assert
  assert.equal(shutdowns, 0)
  assert.equal(unwrapped.notifications[0].level, "error")
  assert.equal(oldLauncher.notifications[0].level, "error")
})

test("when Ctrl-C cancels peer observation, accepted restart remains pending", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({ cwd: ctx.cwd })
    const peerId = "5".repeat(32)
    const peer = await fixture.addPeer(scope, peerId)
    const ui = createCommand(ctx, { cancelOnProgress: true })

    // Act
    await ui.command.handler(`restart ${peerId} --json`, ctx)

    // Assert
    const rows = JSON.parse(ui.notifications[0].message)
    assert.equal(rows.length, 1)
    assert.equal(rows[0].instanceId, peerId)
    assert.equal(rows[0].status, "waiting")
    assert.equal(peer.requests.filter((request) => request.action === "restart-wrapper").length, 1)
  } finally {
    await fixture.close()
  }
})

test("when separate entry URLs bind one host, one endpoint and self-safe command are registered", async () => {
  // Arrange
  const fixture = await createFixture()
  const launchDirectory = path.join(fixture.root, "launch")
  const launchToken = "7".repeat(32)
  const sessionFile = path.join(fixture.root, "session.jsonl")
  await mkdir(launchDirectory, { mode: 0o700 })
  await writeFile(sessionFile, '{"type":"session","id":"persisted-session"}\n', { mode: 0o600 })
  const scope = getScope({ cwd: fixture.cwd })
  const entryPath = fileURLToPath(new URL("../../omp/index.js", import.meta.url))
  const nativeImage = await stat(process.execPath, { bigint: true })
  await writePrivateJson(path.join(launchDirectory, "launch.json"), {
    version: 1,
    token: launchToken,
    pid: process.ppid,
    scope,
    extensionPath: entryPath,
    canRestartWrapper: true,
    lastRestart: null,
    builtinFlags: [],
    native: {
      executable: process.execPath,
      version: "test",
      device: nativeImage.dev.toString(),
      inode: nativeImage.ino.toString(),
    },
  })
  const launchEnvironment = {
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launchDirectory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: launchToken,
  }
  const previousLaunchEnvironment = Object.fromEntries(
    Object.keys(launchEnvironment).map((key) => [key, process.env[key]])
  )
  Object.assign(process.env, launchEnvironment)

  const events = createEventBus()
  const handlers = new Map()
  const commands = []
  function createExtensionApi() {
    return {
      events,
      pi: createSdk(),
      runtime: { flagValues: new Map() },
      on(event, handler) {
        const eventHandlers = handlers.get(event) ?? []
        eventHandlers.push(handler)
        handlers.set(event, eventHandlers)
      },
      registerCommand(name, command) {
        commands.push({ name, command })
      },
      registerMessageRenderer() {},
    }
  }

  const ctx = createContext(fixture.cwd)
  const notifications = []
  let shutdownRequests = 0
  const shutdownRequested = Promise.withResolvers()
  ctx.sessionManager = {
    getSessionId: () => "persisted-session",
    getSessionFile: () => sessionFile,
  }
  ctx.shutdown = () => {
    shutdownRequests += 1
    shutdownRequested.resolve()
  }
  ctx.ui = {
    setStatus() {},
    notify(message, level) {
      notifications.push({ message, level })
    },
  }
  const firstEntryUrl = new URL("../../omp/index.js", import.meta.url)
  firstEntryUrl.searchParams.set("entry", "first")
  const secondEntryUrl = new URL("../../omp/index.js", import.meta.url)
  secondEntryUrl.searchParams.set("entry", "second")

  try {
    const firstEntry = (await import(firstEntryUrl.href)).default
    const secondEntry = (await import(secondEntryUrl.href)).default
    const firstApi = createExtensionApi()
    const secondApi = createExtensionApi()

    // Act
    await firstEntry(firstApi)
    await secondEntry(secondApi)
    for (const handler of handlers.get("session_start") ?? []) {
      await handler({}, ctx)
    }

    // Assert
    const transport = await createTransport(scope)
    const records = await transport.readRecords()
    assert.equal(records.length, 1)
    assert.equal(commands.filter((command) => command.name === "ompi").length, 1)

    await commands[0].command.handler(`restart ${records[0].instanceId} --json`, ctx)
    const outcomes = JSON.parse(notifications[0].message)
    assert.equal(outcomes[0].status, "accepted")
    await shutdownRequested.promise
    assert.equal(shutdownRequests, 1)
  } finally {
    for (const handler of handlers.get("session_shutdown") ?? []) {
      await handler({}, ctx)
    }
    for (const [key, value] of Object.entries(previousLaunchEnvironment)) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
    await fixture.close()
  }
})

test("when take-over receives instance-control options, the session stays running", async () => {
  // Arrange
  const ctx = createContext(process.cwd())
  let shutdownRequested = false
  ctx.shutdown = () => {
    shutdownRequested = true
  }
  const { command, notifications } = createCommand(ctx)

  // Act
  await command.handler("take-over --profile work", ctx)

  // Assert
  assert.equal(shutdownRequested, false)
  assert.equal(notifications[0].level, "error")
})

test("when take-over targets an already managed session, it stays running", async () => {
  // Arrange
  const ctx = createContext(process.cwd())
  let shutdownRequested = false
  ctx.shutdown = () => {
    shutdownRequested = true
  }
  const { command, notifications } = createCommand(ctx, { runtime: {} })

  // Act
  await command.handler("take-over", ctx)

  // Assert
  assert.equal(shutdownRequested, false)
  assert.equal(notifications[0].level, "error")
})

test("when take-over targets an unpersisted session, it stays running", async () => {
  // Arrange
  const ctx = createContext(process.cwd())
  ctx.sessionManager = {
    getSessionId: () => "unpersisted-session",
    getSessionFile: () => undefined,
  }
  let shutdownRequested = false
  ctx.shutdown = () => {
    shutdownRequested = true
  }
  const { command, notifications } = createCommand(ctx)

  // Act
  await command.handler("take-over", ctx)

  // Assert
  assert.equal(shutdownRequested, false)
  assert.equal(notifications[0].level, "error")
})

test("when the take-over dialog is cancelled, the session stays running", async () => {
  // Arrange
  const fixture = await createFixture()
  const executable = path.join(fixture.root, "ompi")
  const sessionFile = path.join(fixture.root, "session.jsonl")
  await writeFile(executable, "#!/bin/sh\nexit 0\n")
  await chmod(executable, 0o755)
  await writeFile(sessionFile, "persisted session\n")
  const previousPath = process.env.PATH
  process.env.PATH = fixture.root
  const ctx = createContext(fixture.cwd)
  ctx.sessionManager = {
    getSessionId: () => "persisted-session",
    getSessionFile: () => sessionFile,
  }
  let shutdownRequested = false
  ctx.shutdown = () => {
    shutdownRequested = true
  }
  const { command, notifications } = createCommand(ctx, { confirmTakeover: async () => false })

  try {
    // Act
    await command.handler("take-over", ctx)

    // Assert
    assert.equal(shutdownRequested, false)
    assert.deepEqual(notifications, [])
  } finally {
    process.env.PATH = previousPath
    await fixture.close()
  }
})

test("when the session switches during take-over confirmation, shutdown is refused", async () => {
  // Arrange
  const fixture = await createFixture()
  const executable = path.join(fixture.root, "ompi")
  const sessionFile = path.join(fixture.root, "session.jsonl")
  const switchedFile = path.join(fixture.root, "switched.jsonl")
  await writeFile(executable, "#!/bin/sh\nexit 0\n")
  await chmod(executable, 0o755)
  await writeFile(sessionFile, "persisted session\n")
  await writeFile(switchedFile, "switched session\n")
  const previousPath = process.env.PATH
  process.env.PATH = fixture.root
  let currentFile = sessionFile
  const ctx = createContext(fixture.cwd)
  ctx.sessionManager = {
    getSessionId: () => "persisted-session",
    getSessionFile: () => currentFile,
  }
  let shutdownRequested = false
  ctx.shutdown = () => {
    shutdownRequested = true
  }
  const { command, notifications } = createCommand(ctx, {
    confirmTakeover: async () => {
      currentFile = switchedFile
      return true
    },
  })

  try {
    // Act
    await command.handler("take-over", ctx)

    // Assert
    assert.equal(shutdownRequested, false)
    assert.equal(notifications[0].level, "error")
  } finally {
    process.env.PATH = previousPath
    await fixture.close()
  }
})

test("when cleanup is requested with JSON, ompi reports and removes a confirmed stale record", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({ cwd: ctx.cwd })
    const instanceId = "d".repeat(32)
    const transport = await createTransport(scope)
    await transport.writeRecord({
      version: 1,
      instanceId,
      scope: scope.id,
      pid: spawnSync("/usr/bin/true").pid,
      cwd: fixture.cwd,
      sessionId: "stale-session",
      sessionFile: null,
      launcherManaged: true,
      state: "running",
      lastRestart: null,
    })
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("cleanup --json", ctx)

    // Assert
    assert.equal(ui.notifications[0].level, "info")
    assert.deepEqual(
      JSON.parse(ui.notifications[0].message).map(({ instanceId, status }) => ({
        instanceId,
        status,
      })),
      [{ instanceId, status: "removed" }]
    )
    await ui.command.handler("cleanup --json", ctx)
    assert.equal(ui.notifications[1].message, "[]")
  } finally {
    await fixture.close()
  }
})

test("when completing cleanup, ompi offers only cleanup options and profile values", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const ui = createCommand(ctx)

    // Act
    const options = ui.command.getArgumentCompletions("cleanup ").map(({ value }) => value)
    const profiles = ui.command
      .getArgumentCompletions("cleanup --profile ")
      .map(({ value }) => value)

    // Assert
    assert.deepEqual(options, [])
    assert.deepEqual(ui.command.getArgumentCompletions("cleanup --"), [
      { value: "cleanup --profile", label: "--profile" },
      { value: "cleanup --json", label: "--json" },
    ])
    assert.deepEqual(profiles, ["cleanup --profile default"])
  } finally {
    await fixture.close()
  }
})

test("when cleanup receives restart-only options, ompi rejects without cleaning records", async () => {
  // Arrange
  const fixture = await createFixture()
  try {
    const ctx = createContext(fixture.cwd)
    const scope = getScope({ cwd: ctx.cwd })
    const instanceId = "e".repeat(32)
    const transport = await createTransport(scope)
    await transport.writeRecord({
      version: 1,
      instanceId,
      scope: scope.id,
      pid: spawnSync("/usr/bin/true").pid,
      cwd: fixture.cwd,
      sessionId: "stale-session",
      sessionFile: null,
      launcherManaged: true,
      state: "running",
      lastRestart: null,
    })
    const ui = createCommand(ctx)

    // Act
    await ui.command.handler("cleanup --no-wait", ctx)

    // Assert
    assert.equal(ui.notifications[0].level, "error")
    assert.equal((await transport.readRecords()).length, 1)
  } finally {
    await fixture.close()
  }
})
