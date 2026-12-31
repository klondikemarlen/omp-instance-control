import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import path from "node:path"
import test from "node:test"

import { getScope } from "../../protocol/index.js"

import {
  assertRestoreOwnersNotLive,
  getCurrentAgentOwner,
  listSavedSessions,
  readRestoreSnapshot,
  saveRestoreName,
  validateRestoreName,
  writeRestoreSnapshot,
} from "../../linux/restore.js"

async function createFixture(t) {
  const root = await mkdtemp(path.join(tmpdir(), "ic-restore-"))
  t.after(() => rm(root, { recursive: true, force: true }))
  const cwd = path.join(root, "worktree")
  const sessionFile = path.join(root, "session.jsonl")
  await mkdir(cwd)
  await writeFile(sessionFile, "persisted session\n", { mode: 0o644 })
  const configRoot = path.join(root, "config")
  const agentDir = path.join(root, "agent")
  const scope = getScope({
    cwd,
    env: {
      HOME: root,
      PI_CONFIG_DIR: configRoot,
      PI_CODING_AGENT_DIR: agentDir,
    },
  })

  return { root, cwd, sessionFile, scope }
}

function createSnapshot(fixture, restoreId, sessionId, sessionFile = fixture.sessionFile) {
  const updatedAt = new Date().toISOString()

  return {
    version: 1,
    restoreId,
    scope: {
      id: fixture.scope.id,
      configRoot: fixture.scope.configRoot,
      profile: fixture.scope.profile,
      agentDir: fixture.scope.agentDir,
    },
    sessionFile,
    sessionId,
    cwd: fixture.cwd,
    resumeArgs: ["--model", "default"],
    owner: {
      bootId: "00000000-0000-0000-0000-000000000000",
      pid: 999999,
      startTime: "1",
    },
    agentOwner: {
      bootId: "00000000-0000-0000-0000-000000000000",
      pid: 999998,
      startTime: "1",
    },
    updatedAt,
  }
}

test("when a restore name already exists, saving another session never retargets it", async (t) => {
  // Arrange
  const fixture = await createFixture(t)
  const first = createSnapshot(fixture, "1".repeat(32), "first-session")
  const second = createSnapshot(fixture, "2".repeat(32), "second-session")
  await writeRestoreSnapshot(fixture.scope, first)
  await writeRestoreSnapshot(fixture.scope, second)
  await saveRestoreName(fixture.scope, "work", first.restoreId)

  // Act / Assert
  await assert.rejects(
    saveRestoreName(fixture.scope, "work", second.restoreId),
    /already exists and cannot be overwritten/
  )
  const saved = await listSavedSessions(fixture.scope)
  assert.deepEqual(saved, [{ name: "work", restoreId: first.restoreId, session: first }])
})

test("when resume arguments contain NUL, snapshot persistence refuses them", async (t) => {
  // Arrange
  const fixture = await createFixture(t)
  const snapshot = createSnapshot(fixture, "5".repeat(32), "unsafe-arguments")
  snapshot.resumeArgs = ["--system-prompt", "bad\u0000argument"]

  // Act / Assert
  await assert.rejects(
    writeRestoreSnapshot(fixture.scope, snapshot),
    /resume arguments are missing or unsafe/
  )
  assert.equal(await readRestoreSnapshot(fixture.scope, snapshot.restoreId), null)
})

test("when a saved file disappears, the list distinguishes its name from healthy sessions", async (t) => {
  // Arrange
  const fixture = await createFixture(t)
  const healthy = createSnapshot(fixture, "3".repeat(32), "healthy-session")
  const missingFile = path.join(fixture.root, "to-be-removed.jsonl")
  await writeFile(missingFile, "persisted session\n", { mode: 0o600 })
  const stale = createSnapshot(fixture, "4".repeat(32), "stale-session", missingFile)
  await writeRestoreSnapshot(fixture.scope, healthy)
  await writeRestoreSnapshot(fixture.scope, stale)
  await saveRestoreName(fixture.scope, "healthy", healthy.restoreId)
  await saveRestoreName(fixture.scope, "stale", stale.restoreId)
  await rm(missingFile)

  // Act
  const saved = await listSavedSessions(fixture.scope)

  // Assert
  assert.equal(saved.length, 2)
  assert.deepEqual(saved[0], { name: "healthy", restoreId: healthy.restoreId, session: healthy })
  assert.equal(saved[1].name, "stale")
  assert.equal(saved[1].restoreId, stale.restoreId)
  assert.match(saved[1].unavailable, /session file is unavailable/)
})

test("when a saved file disappears, saving its session under another name is refused", async (t) => {
  // Arrange
  const fixture = await createFixture(t)
  const stale = createSnapshot(fixture, "4".repeat(32), "stale-session")
  await writeRestoreSnapshot(fixture.scope, stale)
  await saveRestoreName(fixture.scope, "stale", stale.restoreId)
  await rm(fixture.sessionFile)

  // Act / Assert
  await assert.rejects(
    saveRestoreName(fixture.scope, "another-name", stale.restoreId),
    /session file is unavailable/
  )
})

test("when the launcher exited on this boot, a live OMP agent still prevents restore", async () => {
  // Arrange
  const liveAgent = await getCurrentAgentOwner()
  const launcher = spawnSync("/bin/true")
  if (launcher.error) throw launcher.error

  const exitedLauncher = {
    bootId: liveAgent.bootId,
    pid: launcher.pid,
    startTime: "1",
  }

  // Act / Assert
  await assert.rejects(
    assertRestoreOwnersNotLive(exitedLauncher, liveAgent),
    /OMP agent that owns this saved session is still running/
  )
})

test("when the launcher belongs to a previous boot, a live OMP agent still prevents restore", async () => {
  // Arrange
  const liveAgent = await getCurrentAgentOwner()
  const previousLauncher = {
    bootId: "00000000-0000-0000-0000-000000000000",
    pid: liveAgent.pid,
    startTime: liveAgent.startTime,
  }

  // Act / Assert
  await assert.rejects(
    assertRestoreOwnersNotLive(previousLauncher, liveAgent),
    /OMP agent that owns this saved session is still running/
  )
})

test("when a restore name contains safe punctuation, validation preserves it", () => {
  // Arrange
  const name = "work.session-1"

  // Act
  const validated = validateRestoreName(name)

  // Assert
  assert.equal(validated, name)
})

test("when the restore name is the reserved save command, validation refuses it", () => {
  // Arrange
  const name = "save"

  // Act / Assert
  assert.throws(() => validateRestoreName(name), /'save' is reserved/)
})

test("when restore names fall outside the permitted syntax, validation refuses them", () => {
  // Arrange
  const tooLong = "a".repeat(65)
  const invalidNames = ["../work", "-work", "", tooLong]

  // Act / Assert
  for (const name of invalidNames) {
    assert.throws(() => validateRestoreName(name), /Restore names must match/, name)
  }
})
