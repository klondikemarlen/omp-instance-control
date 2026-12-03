import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { mkdtemp, readFile, rm, stat } from "node:fs/promises"
import { tmpdir } from "node:os"
import path from "node:path"
import test from "node:test"

const fixtureURL = new URL("./restart-directory-fixture.js", import.meta.url)
const protocolURL = new URL("../../protocol/index.js", import.meta.url)
const operationId = "restart while awaiting persistence"

async function runWithPendingRestart(t, scenario) {
  const root = await mkdtemp(path.join(tmpdir(), "ic-exit-"))
  t.after(() => rm(root, { recursive: true, force: true }))
  const script = `
    import assert from "node:assert/strict"
    import { readFile, rm } from "node:fs/promises"
    import path from "node:path"
    import { createRestartDirectoryFixture } from ${JSON.stringify(fixtureURL.href)}
    import { createRequest } from ${JSON.stringify(protocolURL.href)}

    const fixture = await createRestartDirectoryFixture({ root: process.argv[1] })
    const { api, ctx, handlers, launchDirectory, record, scope, sessionFile, transport } = fixture
    const operationId = ${JSON.stringify(operationId)}
    await rm(sessionFile)
    const accepted = await transport.request(record, createRequest(record.instanceId, "restart", operationId))
    assert.equal(accepted.data.operationId, operationId)
    assert.equal(fixture.shutdowns, 0)

    const operatorExit = () => api.events.emit("omp-exit-command:exit-requested", { sessionId: ctx.sessionManager.getSessionId() })
    const beforeClose = signal => handlers.get("session_before_shutdown")({ signal }, ctx)
    const shutdown = () => handlers.get("session_shutdown")({}, ctx)
    await (${scenario.toString()})({ ctx, handlers, operatorExit, beforeClose, shutdown })
    assert.equal(fixture.shutdowns, 0)
    assert.deepEqual(await transport.readRecords(), [])
    await assert.rejects(readFile(path.join(launchDirectory, "handoff.json")), { code: "ENOENT" })
    await assert.rejects(readFile(path.join(launchDirectory, "restart-exit-intent.json")), { code: "ENOENT" })
    process.stdout.write(JSON.stringify({ scope: scope.id, instanceId: record.instanceId }), () => process.exit(0))
  `
  const result = spawnSync(process.execPath, ["--input-type=module", "-e", script, root], {
    encoding: "utf8",
    timeout: 5_000,
  })
  assert.equal(result.status, 0, result.stderr || result.error?.message)
  return {
    launchDirectory: path.join(root, "launch"),
    pid: result.pid,
    ...JSON.parse(result.stdout),
  }
}

test("explicit exit remains attributable when a restart is still waiting for transcript persistence", async (t) => {
  const { launchDirectory, pid, scope, instanceId } = await runWithPendingRestart(
    t,
    async ({ operatorExit, beforeClose, shutdown }) => {
      operatorExit()
      const close = new AbortController()
      await beforeClose(close.signal)
      close.abort()
      await shutdown()
    }
  )
  const marker = path.join(launchDirectory, "restart-exit-intent.json")
  const launch = JSON.parse(await readFile(path.join(launchDirectory, "launch.json"), "utf8"))
  assert.deepEqual(JSON.parse(await readFile(marker, "utf8")), {
    version: 1,
    token: launch.token,
    scope,
    instanceId,
    pid,
    operationId,
  })
  assert.equal((await stat(marker)).mode & 0o777, 0o600)
})

test("exit of a switched session does not confirm the previous session's restart", async (t) => {
  const { launchDirectory } = await runWithPendingRestart(
    t,
    async ({ ctx, handlers, operatorExit, beforeClose, shutdown }) => {
      ctx.sessionManager.getSessionId = () => "other-session"
      await handlers.get("session_switch")({}, ctx)
      operatorExit()
      const close = new AbortController()
      await beforeClose(close.signal)
      close.abort()
      await shutdown()
    }
  )
  await assert.rejects(readFile(path.join(launchDirectory, "restart-exit-intent.json")), {
    code: "ENOENT",
  })
})

test("a vetoed operator exit cannot confirm a later clean programmatic shutdown", async (t) => {
  const { launchDirectory } = await runWithPendingRestart(
    t,
    async ({ operatorExit, beforeClose, shutdown }) => {
      operatorExit()
      const abandonedClose = new AbortController()
      await beforeClose(abandonedClose.signal)
      // The host honors the veto without aborting that attempt's signal.
      // A later ctx.shutdown() skips the operator close gate.
      await shutdown()
    }
  )
  await assert.rejects(readFile(path.join(launchDirectory, "restart-exit-intent.json")), {
    code: "ENOENT",
  })
})
