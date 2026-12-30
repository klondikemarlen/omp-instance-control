import assert from "node:assert/strict"
import { chmod, readFile, rename, rm, writeFile } from "node:fs/promises"
import path from "node:path"
import test from "node:test"

import { createRequest } from "../../protocol/index.js"
import { createRestartDirectoryFixture, observationFile } from "./restart-directory-fixture.js"

async function replaceInstalledWrapper(executable) {
  const replacement = `${executable}.new`
  await writeFile(replacement, "#!/bin/sh\nprintf 'ompi 0.19.0\\n'\n", {
    mode: 0o700,
  })
  await rename(replacement, executable)
}

async function materializeTranscript(sessionFile) {
  await writeFile(sessionFile, '{"type":"session","id":"cwd-session"}\n', {
    mode: 0o600,
  })
}

test("when parsed flag metadata is missing, ordinary restart settles but reconstruction refuses", async (t) => {
  // Arrange
  const fixture = await createRestartDirectoryFixture({
    withInstalledWrapper: true,
    supportsResumeOnlyRestart: true,
    missingFlagMetadata: true,
  })
  t.after(() => fixture.close())
  const { ctx, handlers, launchDirectory, record, transport } = fixture

  // Act
  const status = await transport.request(record, createRequest(record.instanceId, "status"))
  const legacyRestart = await transport.request(record, createRequest(record.instanceId, "restart"))
  assert.equal(fixture.shutdowns, 0)

  const request = createRequest(record.instanceId, "restart-wrapper")
  const result = await transport.request(record, request)
  await fixture.shutdownRequested.promise
  await handlers.get("session_shutdown")({}, ctx)

  // Assert
  const handoff = JSON.parse(await readFile(path.join(launchDirectory, "handoff.json"), "utf8"))
  assert.equal(status.data.canRestart, true)
  assert.equal(legacyRestart.error.code, "RESTART_ARGUMENTS_UNAVAILABLE")
  assert.equal(result.data.operationId, request.requestId)
  assert.equal(handoff.operationId, request.requestId)
  assert.equal(handoff.resumeSessionId, "cwd-session")
  assert.equal(handoff.sessionFile, fixture.sessionFile)
  assert.equal(handoff.cwd, fixture.cwd)
  assert.equal(fixture.shutdowns, 1)
})

test("when OMP opens a different transcript, the replacement never registers as online", async (t) => {
  // Arrange
  const previousInstanceId = "a".repeat(32)
  const operationId = "c315370e-c987-4cbc-b974-42b614a62649"

  // Act
  const fixture = await createRestartDirectoryFixture({
    supportsResumeOnlyRestart: true,
    lastRestart: {
      previousInstanceId,
      operationId,
      resumeConversation: {
        sessionId: "original-session",
        sessionFile: "/original/session.jsonl",
        cwd: "/original/project",
      },
    },
  })
  t.after(() => fixture.close())

  // Assert
  assert.equal(fixture.shutdowns, 1)
  assert.deepEqual(await fixture.transport.readRecords(), [])
  const observation = JSON.parse(
    await readFile(observationFile(fixture.scope, previousInstanceId), "utf8")
  )
  assert.equal(observation.operationId, operationId)
  assert.equal(observation.stage, "replacement-failed")
  assert.equal(observation.error, "replacement-session-mismatch")
})

test("when the installed wrapper changes, ordinary restart hands off without a pin", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture({
    withInstalledWrapper: true,
    supportsInstalledWrapperSelection: true,
  })
  const {
    ctx,
    executable,
    handlers,
    launchDirectory,
    nativeTarget,
    record,
    sessionFile,
    transport,
  } = fixture
  const request = createRequest(record.instanceId, "restart-wrapper")
  try {
    await rm(sessionFile)

    // Act
    const first = await transport.request(record, request)
    assert.equal(first.data.operationId, request.requestId)

    await replaceInstalledWrapper(executable)
    const pinned = createRequest(record.instanceId, "restart-wrapper")
    pinned.nativeTarget = nativeTarget
    const duplicate = await transport.request(record, pinned)

    // Assert
    assert.equal(duplicate.data.operationId, request.requestId)
    assert.equal(fixture.shutdowns, 0)

    // Act
    await materializeTranscript(sessionFile)
    await handlers.get("agent_end")({}, ctx)
    await handlers.get("session_shutdown")({}, ctx)

    const handoff = JSON.parse(await readFile(path.join(launchDirectory, "handoff.json"), "utf8"))

    // Assert
    assert.equal(fixture.shutdowns, 1)
    assert.equal(handoff.operationId, request.requestId)
    assert.equal(handoff.restartWrapper, true)
    assert.equal(Object.hasOwn(handoff, "nativeTarget"), false)
  } finally {
    await fixture.close()
  }
})

test("when the first request explicitly pins, an ordinary duplicate does not unpin it", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture({
    withInstalledWrapper: true,
    supportsInstalledWrapperSelection: true,
  })
  const { ctx, handlers, launchDirectory, nativeTarget, record, sessionFile, transport } = fixture
  const first = createRequest(record.instanceId, "restart-wrapper")
  first.nativeTarget = nativeTarget

  try {
    await rm(sessionFile)

    // Act
    const accepted = await transport.request(record, first)
    const duplicate = await transport.request(
      record,
      createRequest(record.instanceId, "restart-wrapper")
    )

    // Assert
    assert.equal(accepted.data.operationId, first.requestId)
    assert.equal(duplicate.data.operationId, first.requestId)
    assert.equal(fixture.shutdowns, 0)

    // Act
    await materializeTranscript(sessionFile)
    await handlers.get("agent_end")({}, ctx)
    await handlers.get("session_shutdown")({}, ctx)

    // Assert
    const handoff = JSON.parse(await readFile(path.join(launchDirectory, "handoff.json"), "utf8"))
    assert.equal(fixture.shutdowns, 1)
    assert.equal(handoff.operationId, first.requestId)
    assert.equal(handoff.restartWrapper, true)
    assert.deepEqual(handoff.nativeTarget, nativeTarget)
  } finally {
    await fixture.close()
  }
})

test("when capability is not boolean true, the handoff retains the admission pin", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture({
    withInstalledWrapper: true,
    supportsInstalledWrapperSelection: "true",
  })
  const { ctx, handlers, launchDirectory, nativeTarget, record, sessionFile, transport } = fixture
  const first = createRequest(record.instanceId, "restart-wrapper")

  try {
    await rm(sessionFile)

    // Act
    const accepted = await transport.request(record, first)
    const duplicate = await transport.request(
      record,
      createRequest(record.instanceId, "restart-wrapper")
    )

    // Assert
    assert.equal(accepted.data.operationId, first.requestId)
    assert.equal(duplicate.data.operationId, first.requestId)
    assert.equal(fixture.shutdowns, 0)

    // Act
    await materializeTranscript(sessionFile)
    await handlers.get("agent_end")({}, ctx)
    await handlers.get("session_shutdown")({}, ctx)

    // Assert
    const handoff = JSON.parse(await readFile(path.join(launchDirectory, "handoff.json"), "utf8"))
    assert.equal(fixture.shutdowns, 1)
    assert.equal(handoff.operationId, first.requestId)
    assert.equal(handoff.restartWrapper, true)
    assert.deepEqual(handoff.nativeTarget, nativeTarget)
  } finally {
    await fixture.close()
  }
})

test("when an explicit pin changes, restart refuses shutdown and permits retry", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture({
    withInstalledWrapper: true,
    supportsInstalledWrapperSelection: true,
  })
  const {
    ctx,
    executable,
    handlers,
    launchDirectory,
    nativeTarget,
    record,
    sessionFile,
    transport,
  } = fixture
  const first = createRequest(record.instanceId, "restart-wrapper")
  first.nativeTarget = nativeTarget
  try {
    await rm(sessionFile)

    // Act
    const accepted = await transport.request(record, first)
    assert.equal(accepted.data.operationId, first.requestId)

    await replaceInstalledWrapper(executable)
    await materializeTranscript(sessionFile)
    await handlers.get("agent_end")({}, ctx)
    const refused = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(fixture.shutdowns, 0)
    assert.equal(refused.data.state, "running")
    assert.equal(refused.data.operationId, null)
    assert.equal(refused.data.refusedRestartOperationId, first.requestId)
    assert.ok(fixture.notifications.some(({ message }) => message.includes("no longer matches")))
    await assert.rejects(readFile(path.join(launchDirectory, "handoff.json")), {
      code: "ENOENT",
    })

    // Act
    const retry = createRequest(record.instanceId, "restart-wrapper")
    const acceptedRetry = await transport.request(record, retry)
    assert.equal(acceptedRetry.data.operationId, retry.requestId)
    await fixture.shutdownRequested.promise
    const pending = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(pending.data.operationId, retry.requestId)
    assert.equal(pending.data.refusedRestartOperationId, first.requestId)
    assert.equal(fixture.shutdowns, 1)
  } finally {
    await fixture.close()
  }
})

test("when the wrapper is unusable, admission or pre-shutdown refuses restart", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture({
    withInstalledWrapper: true,
    supportsInstalledWrapperSelection: true,
  })
  const { ctx, executable, handlers, record, sessionFile, transport } = fixture
  try {
    const moved = `${executable}.moved`
    await rename(executable, moved)

    // Act
    const rejected = await transport.request(
      record,
      createRequest(record.instanceId, "restart-wrapper")
    )

    // Assert
    assert.equal(rejected.error.code, "NATIVE_TARGET_UNAVAILABLE")
    assert.equal(fixture.shutdowns, 0)

    await rename(moved, executable)
    await rm(sessionFile)

    // Act
    const request = createRequest(record.instanceId, "restart-wrapper")
    const accepted = await transport.request(record, request)
    assert.equal(accepted.data.operationId, request.requestId)

    await chmod(executable, 0o600)
    await materializeTranscript(sessionFile)
    await handlers.get("agent_end")({}, ctx)
    const refused = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(fixture.shutdowns, 0)
    assert.equal(refused.data.refusedRestartOperationId, request.requestId)
    assert.ok(
      fixture.notifications.some(({ message }) => message.includes("could not be verified"))
    )

    // Act
    await chmod(executable, 0o700)
    const retry = createRequest(record.instanceId, "restart-wrapper")
    const acceptedRetry = await transport.request(record, retry)
    assert.equal(acceptedRetry.data.operationId, retry.requestId)
    await fixture.shutdownRequested.promise

    // Assert
    assert.equal(fixture.shutdowns, 1)
  } finally {
    await fixture.close()
  }
})

test("when another session is active, the pending wrapper restart waits", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture({
    withInstalledWrapper: true,
    supportsInstalledWrapperSelection: true,
  })
  const { ctx, handlers, record, sessionFile, transport } = fixture
  const otherContext = {
    ...ctx,
    sessionManager: {
      ...ctx.sessionManager,
      getSessionId: () => "other-session",
    },
  }
  try {
    await rm(sessionFile)

    // Act
    const request = createRequest(record.instanceId, "restart-wrapper")
    const accepted = await transport.request(record, request)
    assert.equal(accepted.data.operationId, request.requestId)

    await handlers.get("session_switch")({}, otherContext)
    await materializeTranscript(sessionFile)
    await handlers.get("agent_end")({}, otherContext)
    const waiting = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(waiting.data.operationId, request.requestId)
    assert.equal(waiting.data.refusedRestartOperationId, undefined)
    assert.equal(fixture.shutdowns, 0)
    assert.ok(fixture.notifications.some(({ message }) => message.includes("original session")))

    // Act
    await handlers.get("session_switch")({}, ctx)

    // Assert
    assert.equal(fixture.shutdowns, 1)
  } finally {
    await fixture.close()
  }
})
