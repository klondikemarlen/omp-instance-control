import assert from "node:assert/strict"
import { mkdir, readFile, writeFile } from "node:fs/promises"
import path from "node:path"
import test from "node:test"

import { createTransport } from "../../linux/transport.js"
import { getScope } from "../../protocol/index.js"
import { createCommand, createContext, createFixture } from "./command-fixture.js"
import { createEventBus, createExtensionApi } from "./lifecycle-fixture.js"

import { createGroupCompletions } from "../../omp/create-group-completions.js"
import instanceControl from "../../omp/index.js"

const peerWords = "forest-silver-ocean-stone-breeze"
const remoteId = "a".repeat(32)
const localId = "b".repeat(32)

async function prepareGroupCommand(t, nativeSource, { profile, managed = false } = {}) {
  const fixture = await createFixture()
  t.after(() => fixture.close())
  const ctx = createContext(fixture.cwd)
  const scope = getScope({ cwd: ctx.cwd, profile })
  const executable = path.join(fixture.root, "ompi")
  const audit = path.join(fixture.root, "native-calls.jsonl")
  process.env.PATH = managed ? path.join(fixture.root, "empty") : fixture.root
  if (nativeSource !== undefined) {
    await writeFile(
      executable,
      `#!${process.execPath}
const { appendFileSync } = require("node:fs")
const args = process.argv.slice(2)
const verb = args[1]
const audit = ${JSON.stringify(audit)}
appendFileSync(audit, JSON.stringify({
  args, cwd: process.cwd(), configRoot: process.env.PI_CONFIG_DIR,
}) + "\\n")
${nativeSource}
`,
      { mode: 0o700 }
    )
  }
  const runtime = managed ? { launch: { scope, native: { executable } } } : undefined
  return {
    fixture,
    scope,
    ctx,
    ...createCommand(ctx, { runtime }),
    async createGroupState() {
      const directory = path.join(scope.agentDir, "ompi-control", scope.id)
      await mkdir(directory, { recursive: true, mode: 0o700 })
      await writeFile(path.join(directory, "state.json"), "{}", { mode: 0o600 })
    },
    async nativeCalls() {
      return (await readFile(audit, "utf8")).trimEnd().split("\n").map(JSON.parse)
    },
  }
}

test("when joining a peer, OMP notifies during the wait and asks for confirmation", async (t) => {
  // Arrange
  const { command, ctx, scope, notifications, nativeCalls } = await prepareGroupCommand(
    t,
    `
if (verb !== "join") process.exit(9)
const prompt = (kind, text) => console.log(JSON.stringify({ kind, text }))
async function requestConnection() {
  const replies = require("node:readline").createInterface({ input: process.stdin })
  const next = replies[Symbol.asyncIterator]()
  prompt("waiting", "Waiting for peer to join")
  prompt("confirm", "Approve this exact profile?")
  if (JSON.parse((await next.next()).value) !== true) process.exit(2)
  replies.close()
  process.stdin.pause()
}
requestConnection()
`
  )
  const confirmations = []
  ctx.ui.confirm = async (_title, text, options) => {
    confirmations.push([text, options.initialIndex])
    return true
  }

  // Act
  await command.handler("join alice@workstation --profile work", ctx)

  // Assert
  assert.deepEqual(await nativeCalls(), [
    {
      args: ["control", "join", "--profile", "work", "--ui", "--", "alice@workstation"],
      cwd: ctx.cwd,
      configRoot: scope.configRoot,
    },
  ])
  assert.deepEqual(confirmations, [["Approve this exact profile?", 1]])
  assert.deepEqual(notifications, [
    { message: "Waiting for peer to join\nPress Ctrl-C to cancel.", level: "info" },
  ])
})

test("when Ctrl-C cancels a join wait, OMP stops its helper and removes the input listener", async (t) => {
  // Arrange
  const { command, ctx, notifications, nativeCalls } = await prepareGroupCommand(
    t,
    `
if (verb !== "join") process.exit(9)
setTimeout(() => {
  console.error("Timed out waiting for SIGINT")
  process.exit(2)
}, 5000)
process.on("SIGINT", () => {
  appendFileSync(audit, JSON.stringify({ signal: "SIGINT" }) + "\\n")
  console.error("Private cancellation diagnostic")
  process.exit(1)
})
process.stdin.resume()
console.log(JSON.stringify({ kind: "waiting", text: "Waiting for peer to join" }))
`
  )
  let terminalInput
  ctx.ui.onTerminalInput = (handler) => {
    terminalInput = handler
    return () => {
      terminalInput = undefined
    }
  }
  const waiting = Promise.withResolvers()
  const notify = ctx.ui.notify
  ctx.ui.notify = (message, level) => {
    notify(message, level)
    if (message.startsWith("Waiting for peer")) {
      waiting.resolve()
    }
  }

  // Act
  const join = command.handler("join alice@localhost", ctx)
  await Promise.race([
    waiting.promise,
    join.then(() => {
      throw new Error("Join ended before the waiting notification")
    }),
  ])
  const consumed = terminalInput("\u0003")
  await join

  // Assert
  assert.deepEqual(consumed, { consume: true })
  assert.deepEqual((await nativeCalls()).at(-1), { signal: "SIGINT" })
  assert.deepEqual(notifications, [
    { message: "Waiting for peer to join\nPress Ctrl-C to cancel.", level: "info" },
    { message: "Join interrupted.", level: "info" },
  ])
  assert.equal(terminalInput, undefined)
})

test("when revoking a quoted member, the helper receives literal words and profile", async (t) => {
  // Arrange
  const { command, ctx, nativeCalls } = await prepareGroupCommand(t, "")

  // Act
  await command.handler(`revoke "${peerWords}" --profile 'work'`, ctx)

  // Assert
  const [call] = await nativeCalls()
  assert.deepEqual(call.args, ["control", "revoke", "--profile", "work", "--ui", "--", peerWords])
})

test("when linked members are cached, join suggests no peer operands", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "_group-complete") {
  console.log(JSON.stringify({ linked: true, members: [${JSON.stringify(peerWords)}], targets: [] }))
}
`,
    { managed: true, profile: "work" }
  )
  await helper.createGroupState()
  await helper.refreshCompletions(helper.ctx)

  // Act
  const revoke = helper.command.getArgumentCompletions("revoke forest")
  const join = helper.command.getArgumentCompletions("join forest")

  // Assert
  assert.deepEqual(revoke, [{ value: `revoke ${peerWords}`, label: peerWords }])
  assert.deepEqual(join, [])
})

test("when linked, completion offers only the verified launcher's targets for the selected profile", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb !== "_group-complete") process.exit(9)
console.log(JSON.stringify({ linked: true, members: [${JSON.stringify(peerWords)}], targets: [${JSON.stringify(remoteId)}] }))
`,
    { managed: true, profile: "work" }
  )
  const { command, ctx, fixture, scope } = helper
  await fixture.addPeer(scope, localId)
  await helper.createGroupState()

  // Act
  await helper.refreshCompletions(ctx)

  // Assert
  assert.deepEqual(
    command.getArgumentCompletions("revoke forest").map((item) => item.value),
    [`revoke ${peerWords}`]
  )
  assert.deepEqual(
    command.getArgumentCompletions("send a").map((item) => item.value),
    [`send ${remoteId}`]
  )
  assert.deepEqual(command.getArgumentCompletions("restart b"), [])
  assert.deepEqual(command.getArgumentCompletions("send --profile default a"), [])
})

test("when the verified launcher returns a partial list, OMP preserves both JSON rows and warns", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "_group-complete") {
  console.log(JSON.stringify({ linked: true, members: [${JSON.stringify(peerWords)}], targets: [${JSON.stringify(remoteId)}] }))
} else if (verb === "list") {
  console.log(JSON.stringify([
    { member: ${JSON.stringify(peerWords)}, status: "empty" },
    { member: "birch-harbor-slate-cloud-flame", status: "unreachable" },
  ]))
  process.exitCode = 1
} else {
  process.exitCode = 9
}
`,
    { managed: true, profile: "work" }
  )
  const local = await helper.fixture.addPeer(helper.scope, localId)
  await helper.createGroupState()

  // Act
  await helper.command.handler("list --json", helper.ctx)

  // Assert
  assert.deepEqual(JSON.parse(helper.notifications[0].message), [
    { member: peerWords, status: "empty" },
    { member: "birch-harbor-slate-cloud-flame", status: "unreachable" },
  ])
  assert.equal(helper.notifications[0].level, "warning")
  assert.deepEqual(helper.command.getArgumentCompletions("revoke forest"), [
    { value: `revoke ${peerWords}`, label: peerWords },
  ])
  assert.deepEqual(helper.command.getArgumentCompletions("send a"), [
    { value: `send ${remoteId}`, label: remoteId },
  ])
  assert.deepEqual(local.requests, [])
})

test("when steering a linked session, the verified launcher receives the literal message", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb !== "steer") process.exit(9)
console.log(JSON.stringify({ instanceId: args[6], status: "submitted", data: { messageId: "test-message", delivery: "steer" } }))
`,
    { managed: true, profile: "work" }
  )
  const local = await helper.fixture.addPeer(helper.scope, localId)
  await helper.createGroupState()
  const text = " --profile ignored\n'$(whoami)' still literal  "

  // Act
  await helper.command.handler(`steer ${remoteId} ${text}`, helper.ctx)

  // Assert
  assert.deepEqual(await helper.nativeCalls(), [
    {
      args: ["control", "steer", "--profile", "work", "--json", "--group-aware", remoteId, text],
      cwd: helper.ctx.cwd,
      configRoot: helper.scope.configRoot,
    },
  ])
  assert.match(helper.notifications.at(-1).message, /submitted test-message steer/)
  assert.deepEqual(local.requests, [])
})

test("when restarting all now, OMP reports acceptance from the verified launcher", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb !== "restart") process.exit(9)
console.log(JSON.stringify([{ instanceId: ${JSON.stringify(remoteId)}, status: "accepted" }]))
`,
    { managed: true, profile: "work" }
  )
  const local = await helper.fixture.addPeer(helper.scope, localId)
  await helper.createGroupState()

  // Act
  await helper.command.handler("restart all now --json", helper.ctx)

  // Assert
  assert.deepEqual(await helper.nativeCalls(), [
    {
      args: ["control", "restart", "--profile", "work", "--json", "--group-aware", "all", "now"],
      cwd: helper.ctx.cwd,
      configRoot: helper.scope.configRoot,
    },
  ])
  assert.deepEqual(JSON.parse(helper.notifications.at(-1).message), [
    { instanceId: remoteId, status: "accepted" },
  ])
  assert.deepEqual(local.requests, [])
})

test("when group members have multiple live sessions, OMP lists each account and fingerprint once", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "list") {
  console.log(JSON.stringify([
    {
      member: "forest-silver-ocean-stone-breeze",
      memberName: "dev@workstation",
      instanceId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      status: "online",
    },
    {
      member: "birch-harbor-slate-cloud-flame",
      memberName: "dev@laptop",
      instanceId: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      status: "online",
    },
    {
      member: "forest-silver-ocean-stone-breeze",
      memberName: "dev@workstation",
      record: { instanceId: "cccccccccccccccccccccccccccccccc" },
      status: "online",
    },
  ]))
}
if (verb === "_group-complete") {
  console.log(JSON.stringify({ linked: true, targets: [] }))
}
`
  )
  await helper.createGroupState()

  // Act
  await helper.command.handler("list", helper.ctx)

  // Assert
  assert.deepEqual(helper.notifications, [
    {
      level: "info",
      message: [
        "3 reachable",
        "dev@workstation (forest-silver-ocean-stone-breeze)",
        "  aaaaaaaaaaaa  online",
        "  cccccccccccc  online",
        "dev@laptop (birch-harbor-slate-cloud-flame)",
        "  bbbbbbbbbbbb  online",
      ].join("\n"),
    },
  ])
})

test("when restarting a named member, OMP shows its account instead of its fingerprint", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "restart") {
  console.log(JSON.stringify([
    {
      member: "forest-silver-ocean-stone-breeze",
      memberName: "dev@workstation",
      instanceId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      status: "accepted",
    },
    {
      member: "forest-silver-ocean-stone-breeze",
      memberName: "dev@workstation",
      instanceId: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      status: "blocked",
      error: "session busy\\ntry again after saving",
    },
  ]))
  process.exitCode = 1
}
`
  )
  await helper.createGroupState()

  // Act
  await helper.command.handler("restart all", helper.ctx)

  // Assert
  assert.deepEqual(helper.notifications.at(-1), {
    level: "warning",
    message: [
      "1 accepted, 1 blocked",
      "dev@workstation",
      "  aaaaaaaaaaaa  accepted",
      "  bbbbbbbbbbbb  blocked  session busy\\u000atry again after saving",
    ].join("\n"),
  })
})

test("when a group list is incomplete, OMP shows the rows before the diagnostic without suggesting local cleanup", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "list") {
  console.log(JSON.stringify([
    { member: "forest-silver-ocean-stone-breeze", status: "empty" },
    { member: "birch-harbor-slate-cloud-flame", status: "unreachable", error: "route unavailable" },
    { status: "batch", batch: "1 restarted" },
  ]))
  console.error("Group list incomplete")
  process.exitCode = 1
}
if (verb === "_group-complete") {
  console.log(JSON.stringify({ linked: true, targets: [] }))
}
`
  )
  await helper.createGroupState()

  // Act
  await helper.command.handler("list", helper.ctx)

  // Assert
  assert.deepEqual(helper.notifications, [
    {
      level: "warning",
      message: [
        "1 empty, 1 unreachable, 1 batch",
        "forest-silver-ocean-stone-breeze",
        "  online (no participating sessions)",
        "birch-harbor-slate-cloud-flame",
        "  unreachable (launch count unknown)",
        "batch  1 restarted",
      ].join("\n"),
    },
    { level: "warning", message: "Group list incomplete" },
  ])
})

test("when a group list exits unsuccessfully with partial rows, send completion includes the reachable peer", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "list") {
  console.log(JSON.stringify([
    { member: "forest-silver-ocean-stone-breeze", status: "online", instanceId: ${JSON.stringify(remoteId)} },
    { member: "birch-harbor-slate-cloud-flame", status: "unreachable", error: "route unavailable" },
  ]))
  console.error("Group list incomplete")
  process.exitCode = 1
}
if (verb === "_group-complete") {
  console.log(JSON.stringify({ linked: true, targets: [${JSON.stringify(remoteId)}] }))
}
`
  )
  await helper.createGroupState()

  // Act
  await helper.command.handler("list", helper.ctx)
  const candidates = helper.command.getArgumentCompletions("send a")

  // Assert
  assert.deepEqual(
    candidates.map((item) => item.value),
    [`send ${remoteId}`]
  )
})

test("when an identity leaves its group, restart completion switches from group to local targets", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
const { existsSync, writeFileSync } = require("node:fs")
if (verb === "leave") {
  writeFileSync("left", "")
} else if (verb === "_group-complete") {
  const linked = !existsSync("left")
  const targets = linked ? [${JSON.stringify(remoteId)}] : []
  console.log(JSON.stringify({ linked, members: [], targets }))
  process.on("exit", (code) => appendFileSync(audit, JSON.stringify({ linked, code }) + "\\n"))
} else {
  process.exitCode = 9
}
`
  )
  await helper.fixture.addPeer(helper.scope, localId)
  await helper.createGroupState()
  await helper.refreshCompletions(helper.ctx)

  // Act
  const localWhileLinked = helper.command.getArgumentCompletions("restart b")
  const remoteWhileLinked = helper.command.getArgumentCompletions(`restart ${remoteId}`)
  await helper.command.handler("leave", helper.ctx)

  // Assert
  assert.deepEqual(localWhileLinked, [])
  assert.deepEqual(remoteWhileLinked, [{ value: `restart ${remoteId}`, label: remoteId }])
  const lookups = (await helper.nativeCalls()).filter((call) => "linked" in call)
  assert.deepEqual(lookups, [
    { linked: true, code: 0 },
    { linked: false, code: 0 },
  ])

  assert.deepEqual(helper.command.getArgumentCompletions(`restart ${remoteId}`), [])
  assert.deepEqual(helper.command.getArgumentCompletions("restart b"), [
    { value: `restart ${localId}`, label: localId },
  ])
})

test("when a refresh fails, group suggestions distinguish failure from an unlinked identity", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb !== "_group-complete" || require("node:fs").existsSync("offline")) process.exit(1)
console.log('{"linked":false,"members":[],"targets":[]}')
`
  )
  await helper.createGroupState()
  const completions = createGroupCompletions(() => undefined)
  await completions.refresh(helper.scope, helper.ctx.cwd)
  const unlinked = completions.suggestions(helper.scope)
  await writeFile(path.join(helper.ctx.cwd, "offline"), "")

  // Act
  await completions.refresh(helper.scope, helper.ctx.cwd, { force: true })

  // Assert
  assert.deepEqual(unlinked, { linked: false, members: [], targets: [] })
  assert.equal(completions.suggestions(helper.scope), undefined)
})

test("when ordinary OMP starts an enrolled group, it does not become a target", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "_group-complete") console.log('{"members":[],"targets":[]}')
`
  )
  await helper.createGroupState()
  const handlers = new Map()
  const { api } = createExtensionApi(createEventBus(), handlers)
  helper.ctx.ui.setStatus = () => {}
  await instanceControl(api)

  // Act
  await handlers.get("session_start")({}, helper.ctx)

  // Assert
  assert.deepEqual(
    (await helper.nativeCalls()).map(({ args }) => args),
    [
      ["control", "_group-start", "--profile", "default"],
      ["control", "_group-complete", "--profile", "default"],
    ]
  )
  const transport = await createTransport(helper.scope)
  assert.deepEqual(await transport.readRecords(), [])
  await handlers.get("session_shutdown")({}, helper.ctx)
})

test("when the helper is outdated, a group restart cannot silently become local", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (args.includes("--group-aware")) {
  console.error("flag provided but not defined: -group-aware")
  process.exitCode = 2
} else {
  console.log(JSON.stringify([{ status: "accepted" }]))
}
`
  )
  await helper.createGroupState()
  const local = await helper.fixture.addPeer(helper.scope, "b".repeat(32))

  // Act
  await helper.command.handler("restart all", helper.ctx)

  // Assert
  assert.deepEqual(await helper.nativeCalls(), [
    {
      args: ["control", "restart", "--profile", "default", "--json", "--group-aware", "all"],
      cwd: helper.ctx.cwd,
      configRoot: helper.scope.configRoot,
    },
  ])
  assert.match(helper.notifications.at(-1).message, /Install or update the native ompi helper/)
  assert.deepEqual(local.requests, [])
})

test("when the group restart outcome is unknown, OMP warns without retrying locally", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
console.error("group restart outcome unknown; check list before retrying: EOF")
process.exitCode = 1
`
  )
  await helper.createGroupState()
  const local = await helper.fixture.addPeer(helper.scope, "b".repeat(32))

  // Act
  await helper.command.handler("restart all", helper.ctx)

  // Assert
  assert.deepEqual(await helper.nativeCalls(), [
    {
      args: ["control", "restart", "--profile", "default", "--json", "--group-aware", "all"],
      cwd: helper.ctx.cwd,
      configRoot: helper.scope.configRoot,
    },
  ])
  assert.deepEqual(helper.notifications.at(-1), {
    level: "error",
    message: "group restart outcome unknown; check list before retrying: EOF",
  })
  assert.deepEqual(local.requests, [])
})

test("when displaying identity, OMP shows the fingerprint in the local review", async (t) => {
  // Arrange
  const { command, ctx, nativeCalls, notifications } = await prepareGroupCommand(
    t,
    `
if (verb !== "identity") process.exit(9)
console.log(JSON.stringify({ kind: "info", text: "Fingerprint: forest-silver-ocean-stone-breeze" }))
`
  )
  let review
  ctx.ui.custom = (factory) => {
    const { promise, resolve } = Promise.withResolvers()
    const view = factory(undefined, undefined, { matches: () => false }, resolve)
    review = view.render(80).join("\n")
    view.handleInput("\r")
    return promise
  }

  // Act
  await command.handler("identity", ctx)

  // Assert
  assert.deepEqual(
    (await nativeCalls()).map(({ args }) => args),
    [["control", "identity", "--ui"]]
  )
  assert.match(review, /Fingerprint: forest-silver-ocean-stone-breeze/)
  assert.deepEqual(notifications, [])
})

test("when completing identity, only help is offered", async (t) => {
  // Arrange
  const { command } = await prepareGroupCommand(t)

  // Act
  const options = command.getArgumentCompletions("identity --")
  const profiles = command.getArgumentCompletions("identity --profile ")
  const inline = command.getArgumentCompletions("identity --profile=")

  // Assert
  assert.deepEqual(options, [{ value: "identity --help", label: "--help" }])
  assert.deepEqual(profiles, [])
  assert.deepEqual(inline, [])
})

for (const args of ["identity --profile work", "identity --profile=work"]) {
  test(`when given ${args}, identity rejects the profile override`, async (t) => {
    // Arrange
    const { command, ctx, notifications } = await prepareGroupCommand(t)

    // Act
    await command.handler(args, ctx)

    // Assert
    assert.equal(notifications.length, 1)
    assert.equal(notifications[0].level, "error")
    assert.match(notifications[0].message, /Unknown option.*--profile/)
  })
}

test("when the native helper is missing, the plugin explains the requirement", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(t)

  // Act
  await helper.command.handler("identity", helper.ctx)

  // Assert
  assert.equal(helper.notifications.at(-1).level, "error")
  assert.match(helper.notifications.at(-1).message, /Install or update the native ompi helper/)
})
