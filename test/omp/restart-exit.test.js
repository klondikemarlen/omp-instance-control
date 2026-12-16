import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { mkdtemp, rm } from "node:fs/promises"
import { tmpdir } from "node:os"
import path from "node:path"
import test from "node:test"

const fixtureURL = new URL("./restart-directory-fixture.js", import.meta.url)
const protocolURL = new URL("../../protocol/index.js", import.meta.url)
const operationId = "restart while awaiting persistence"

test("when a restart waits for its first saved response, acceptance leaves evidence before shutdown", async (t) => {
  // Arrange
  const root = await mkdtemp(path.join(tmpdir(), "ic-exit-"))
  t.after(() => rm(root, { recursive: true, force: true }))
  const script = `
    import assert from "node:assert/strict"
    import { readFile, rm, stat } from "node:fs/promises"
    import path from "node:path"
    import { createRestartDirectoryFixture } from ${JSON.stringify(fixtureURL.href)}
    import { createRequest } from ${JSON.stringify(protocolURL.href)}

    const fixture = await createRestartDirectoryFixture({ root: process.argv[1] })
    const { launchDirectory, record, scope, sessionFile, transport } = fixture
    const operationId = ${JSON.stringify(operationId)}
    await rm(sessionFile)
    const accepted = await transport.request(record, createRequest(record.instanceId, "restart", operationId))
    assert.equal(accepted.data.operationId, operationId)
    assert.equal(fixture.shutdowns, 0)

    const marker = path.join(launchDirectory, "restart-accepted.json")
    const launch = JSON.parse(await readFile(path.join(launchDirectory, "launch.json"), "utf8"))
    assert.deepEqual(JSON.parse(await readFile(marker, "utf8")), {
      version: 1,
      token: launch.token,
      scope: scope.id,
      instanceId: record.instanceId,
      pid: process.pid,
      operationId,
    })
    assert.equal((await stat(marker)).mode & 0o777, 0o600)
    await assert.rejects(readFile(path.join(launchDirectory, "handoff.json")), { code: "ENOENT" })
    process.exit(0)
  `

  // Act: run with an actual parent PID in the launch record.
  const result = spawnSync(process.execPath, ["--input-type=module", "-e", script, root], {
    encoding: "utf8",
    timeout: 5_000,
  })

  // Assert: the child's acknowledgement and private marker agreed before teardown.
  assert.equal(result.status, 0, result.stderr || result.error?.message)
})
