import assert from "node:assert/strict"
import { mkdir, readFile, writeFile } from "node:fs/promises"
import path from "node:path"
import test from "node:test"

import { createTransport } from "../../linux/transport.js"
import { getScope } from "../../protocol/index.js"
import { createCommand, createContext, createFixture } from "./command-fixture.js"
import { createEventBus, createExtensionApi } from "./lifecycle-fixture.js"

import instanceControl from "../../omp/index.js"

const peerWords = "forest-silver-ocean-stone-breeze"
const remoteId = "a".repeat(32)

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
appendFileSync(${JSON.stringify(audit)}, JSON.stringify({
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

test("when joining from a quoted path, the card stays literal and the code stays private", async (t) => {
  // Arrange
  const { command, ctx, scope, notifications, nativeCalls } = await prepareGroupCommand(
    t,
    `
if (verb !== "join") process.exit(9)
const prompt = (kind, text) => console.log(JSON.stringify({ kind, text }))
async function requestConnection() {
  const replies = require("node:readline").createInterface({ input: process.stdin })
  const next = replies[Symbol.asyncIterator]()
  prompt("info", "Review full peer fingerprint")
  prompt("confirm", "Approve this exact profile?")
  if (JSON.parse((await next.next()).value) !== true) process.exit(2)
  prompt("secret", "Enter one-use code")
  if (JSON.parse((await next.next()).value) !== "test-code") process.exit(3)
  process.stdout.write('{"kind":"input",')
  process.stdout.write('"text":"Save card"}\\n')
  if (JSON.parse((await next.next()).value) !== "./My Reply.ompi") process.exit(4)
  prompt("info", "One-use code: shown-only-in-dialog")
  replies.close()
  process.stdin.pause()
}
requestConnection()
`
  )
  const prompts = []
  ctx.ui.custom = (factory) => {
    const { promise, resolve } = Promise.withResolvers()
    const keybindings = {
      matches: () => false,
    }
    const view = factory(undefined, undefined, keybindings, resolve)
    prompts.push(view.render(120).slice(2, -2))
    view.handleInput("\r")
    return promise
  }
  ctx.ui.confirm = async (_title, text, options) => {
    prompts.push([text, options.initialIndex])
    return true
  }
  ctx.ui.input = async (text, _placeholder, options) => {
    prompts.push([text, options.secret])
    return options.secret ? "test-code" : "./My Reply.ompi"
  }
  const cardPath = "./cards/a $(touch should-not-exist);'s ompi"

  // Act
  await command.handler(`join "${cardPath}"`, ctx)

  // Assert
  assert.deepEqual(await nativeCalls(), [
    {
      args: ["control", "join", "--profile", "default", "--ui", "--", cardPath],
      cwd: ctx.cwd,
      configRoot: scope.configRoot,
    },
  ])
  assert.deepEqual(prompts, [
    ["Review full peer fingerprint"],
    ["Approve this exact profile?", 1],
    ["Enter one-use code", true],
    ["Save card", false],
    ["One-use code: shown-only-in-dialog"],
  ])
  assert.deepEqual(notifications, [])
})

test("when linked, live commands and completions use the verified launcher", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
switch (verb) {
  case "_group-start": break
  case "_group-complete":
    console.log(JSON.stringify({ linked: true, pending: [${JSON.stringify(peerWords)}], members: [${JSON.stringify(peerWords)}], targets: [${JSON.stringify(remoteId)}] }))
    break
  case "list":
    console.log(JSON.stringify([
      { member: ${JSON.stringify(peerWords)}, status: "empty" },
      { member: "birch-harbor-slate-cloud-flame", status: "unreachable" },
    ]))
    process.exitCode = 1
    break
  case "steer":
    console.log(JSON.stringify({ instanceId: args[6], status: "submitted", data: { messageId: "test-message", delivery: "steer" } }))
    break
  case "restart":
    console.log(JSON.stringify([{ instanceId: ${JSON.stringify(remoteId)}, status: "accepted" }]))
    break
  default: process.exitCode = 9
}
`,
    { managed: true, profile: "work" }
  )
  const { command, ctx, fixture, notifications, scope } = helper
  const localId = "b".repeat(32)
  await fixture.addPeer(scope, localId)
  await helper.createGroupState()

  // Act and Assert
  await helper.refreshCompletions(ctx)

  assert.deepEqual(
    command.getArgumentCompletions("join forest").map((item) => item.value),
    [`join ${peerWords}`]
  )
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

  const text = " --profile ignored\n'$(whoami)' still literal  "
  await command.handler("list --json", ctx)
  await command.handler(`steer ${remoteId} ${text}`, ctx)
  await command.handler("restart all now --json", ctx)

  const calls = await helper.nativeCalls()
  assert.deepEqual(calls.filter(({ args }) => args[1] === "steer")[0].args, [
    "control",
    "steer",
    "--profile",
    "work",
    "--json",
    "--group-aware",
    remoteId,
    text,
  ])
  assert.deepEqual(calls.filter(({ args }) => args[1] === "restart")[0].args, [
    "control",
    "restart",
    "--profile",
    "work",
    "--json",
    "--group-aware",
    "all",
    "now",
  ])
  assert.deepEqual(
    JSON.parse(notifications[0].message).map((row) => row.status),
    ["empty", "unreachable"]
  )
  assert.equal(notifications[0].level, "warning")
  assert.match(notifications[1].message, /submitted test-message steer/)
  assert.deepEqual(JSON.parse(notifications.at(-1).message), [
    { instanceId: remoteId, status: "accepted" },
  ])
})

test("when an identity is not linked, completion still offers local targets", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "_group-complete") console.log('{"linked":false,"pending":[],"members":[],"targets":[]}')
`
  )
  const localId = "b".repeat(32)
  await helper.fixture.addPeer(helper.scope, localId)
  await helper.createGroupState()

  // Act
  await helper.refreshCompletions(helper.ctx)

  // Assert
  assert.deepEqual(
    helper.command.getArgumentCompletions("restart b").map((item) => item.value),
    [`restart ${localId}`]
  )
})

test("when ordinary OMP starts an enrolled group, it does not become a target", async (t) => {
  // Arrange
  const helper = await prepareGroupCommand(
    t,
    `
if (verb === "_group-complete") console.log('{"pending":[],"members":[],"targets":[]}')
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

  // Act
  await helper.command.handler("restart all", helper.ctx)

  // Assert
  assert.deepEqual(
    (await helper.nativeCalls()).map(({ args }) => args.slice(1)),
    [["restart", "--profile", "default", "--json", "--group-aware", "all"]]
  )
  assert.match(helper.notifications.at(-1).message, /Install or update the native ompi helper/)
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
