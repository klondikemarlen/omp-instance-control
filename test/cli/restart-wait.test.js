import assert from "node:assert/strict"
import test from "node:test"

import { restartInstances } from "../../cli/client.js"
import { waitForRestarts } from "../../cli/restart-wait.js"

const ORIGINAL_ID = "a".repeat(32)
const REPLACEMENT_ID = "b".repeat(32)
const OPERATION_ID = "restart-operation"

function makeRecord(instanceId, pid, lastRestart = null) {
  return {
    instanceId,
    pid,
    cwd: "/project",
    state: "running",
    lastRestart,
  }
}

function acceptedRow(record, operationId = OPERATION_ID) {
  return {
    record,
    instanceId: record.instanceId,
    status: "accepted",
    data: { state: "accepted", operationId },
  }
}

function liveStatus(record, lastRestart = record.lastRestart) {
  return {
    state: "running",
    instanceId: record.instanceId,
    pid: record.pid,
    cwd: record.cwd,
    lastRestart,
    launcherManaged: true,
    canRestart: true,
  }
}

test("when the original refuses this restart, waiting ends without treating older refusals as failures", async () => {
  // Arrange
  const original = makeRecord(ORIGINAL_ID, 42)
  const refusals = ["previous-operation", OPERATION_ID]
  const transport = {
    async readRecords() {
      return [original]
    },
    async request() {
      assert.notEqual(refusals.length, 0, "observation continued after refusal")
      return {
        ok: true,
        data: {
          ...liveStatus(original),
          refusedRestartOperationId: refusals.shift(),
        },
      }
    },
    async restartExited() {
      assert.fail("a live original must not be classified from exit evidence")
    },
  }

  // Act
  const [row] = await waitForRestarts(transport, [acceptedRow(original)])

  // Assert
  assert.deepEqual(refusals, [])
  assert.equal(row.status, "failed")
  assert.equal(row.errorCode, "NATIVE_RESTART_REFUSED")
})

test("when a correlated replacement reuses the original PID, observation completes without replaying restart", async () => {
  // Arrange
  const original = makeRecord(ORIGINAL_ID, 42)
  const replacement = makeRecord(REPLACEMENT_ID, original.pid, {
    operationId: OPERATION_ID,
    previousInstanceId: original.instanceId,
  })
  const sentActions = []
  let restartAccepted = false
  const transport = {
    async readRecords() {
      return restartAccepted ? [replacement] : [original]
    },
    async request(record, request) {
      sentActions.push(request.action)
      if (request.action === "restart-wrapper") {
        restartAccepted = true
        return { ok: true, data: { state: "accepted", operationId: OPERATION_ID } }
      }
      return { ok: true, data: liveStatus(replacement) }
    },
    async restartExited() {
      return true
    },
  }

  // Act
  const accepted = await restartInstances(transport, { instanceId: original.instanceId })

  const progressStatuses = []
  const rows = await waitForRestarts(transport, accepted, {
    onProgress(progress) {
      progressStatuses.push(progress[0].status)
    },
  })

  // Assert
  assert.deepEqual(sentActions, ["restart-wrapper", "status"])
  assert.deepEqual(progressStatuses, ["waiting", "restarted"])
  assert.equal(rows[0].status, "restarted")
  assert.equal(rows[0].data.instanceId, replacement.instanceId)
})

test("when only one missing peer has exact explicit exit evidence, the other stays pending", async () => {
  // Arrange
  const exited = makeRecord(ORIGINAL_ID, 42)
  const pending = makeRecord(`${ORIGINAL_ID.slice(0, -1)}b`, 43)
  const controller = new AbortController()
  const cancellation = new Error("stop watching the outstanding peer")
  let latestStatuses
  const transport = {
    async readRecords() {
      return []
    },
    async request() {
      assert.fail("absent instances must not receive requests")
    },
    async restartExited(instanceId, operationId) {
      if (instanceId === exited.instanceId) return operationId === OPERATION_ID
      return instanceId === pending.instanceId && operationId === "previous-operation"
    },
  }
  const accepted = [acceptedRow(exited), acceptedRow(pending)]

  // Act
  const waiting = waitForRestarts(transport, accepted, {
    signal: AbortSignal.any([controller.signal, AbortSignal.timeout(2_000)]),
    onProgress(progress) {
      latestStatuses = progress.map((row) => [row.instanceId, row.status])
      if (progress[0].status === "exited" && progress[1].status === "restarting") {
        controller.abort(cancellation)
      }
    },
  })

  // Assert
  await assert.rejects(waiting, (error) => error === cancellation)
  assert.deepEqual(latestStatuses, [
    [exited.instanceId, "exited"],
    [pending.instanceId, "restarting"],
  ])
})

test("when a launcher accepts restart now, observation never probes the stalled original", async () => {
  // Arrange
  const original = makeRecord(ORIGINAL_ID, 42)
  let replacement
  let discoveryReads = 0
  const requests = []
  const transport = {
    async readRecords() {
      discoveryReads++
      return discoveryReads <= 2 ? [original] : [replacement]
    },
    async request(record, request) {
      requests.push([request.action, record.instanceId])
      if (request.action === "restart-now" && record.instanceId === ORIGINAL_ID) {
        replacement = makeRecord(REPLACEMENT_ID, 43, {
          operationId: request.requestId,
          previousInstanceId: ORIGINAL_ID,
        })
        return {
          ok: true,
          data: {
            state: "accepted",
            operationId: request.requestId,
          },
        }
      }
      const data = liveStatus(record)
      return {
        ok: true,
        data,
      }
    },
  }

  // Act
  const accepted = await restartInstances(transport, {
    instanceId: ORIGINAL_ID,
    isEmergency: true,
  })
  const [result] = await waitForRestarts(transport, accepted, {
    isEmergency: true,
    signal: AbortSignal.timeout(2_000),
  })

  // Assert
  assert.deepEqual(requests, [
    ["restart-now", ORIGINAL_ID],
    ["status", REPLACEMENT_ID],
  ])
  assert.equal(result.status, "restarted")
  assert.equal(result.data.instanceId, REPLACEMENT_ID)
})

test("when replacement metadata does not match, observation ignores the unrelated record", async () => {
  // Arrange
  const original = makeRecord(ORIGINAL_ID, 42)
  const unrelatedRecord = makeRecord(REPLACEMENT_ID, 43, {
    operationId: OPERATION_ID,
    previousInstanceId: "c".repeat(32),
  })
  const controller = new AbortController()
  const cancellation = new Error("stop observing")
  const progressStatuses = []
  let statusRequests = 0
  const transport = {
    async readRecords() {
      return [unrelatedRecord]
    },
    async request() {
      statusRequests += 1
      assert.fail("a record with mismatched correlation must not be probed")
    },
  }

  // Act
  const waiting = waitForRestarts(transport, [acceptedRow(original)], {
    signal: controller.signal,
    onProgress(progress) {
      progressStatuses.push(progress[0].status)
      if (progress[0].status === "restarting") {
        controller.abort(cancellation)
      }
    },
  })

  // Assert
  await assert.rejects(waiting, (error) => error === cancellation)
  assert.deepEqual(progressStatuses, ["waiting", "restarting"])
  assert.equal(statusRequests, 0)
})

test("when a replacement endpoint is closing, observation treats it as transient teardown", async () => {
  // Arrange
  const original = makeRecord(ORIGINAL_ID, 42)
  const replacement = makeRecord(REPLACEMENT_ID, 43, {
    operationId: OPERATION_ID,
    previousInstanceId: original.instanceId,
  })
  const controller = new AbortController()
  const cancellation = new Error("stop after transient teardown")
  const progressStatuses = []
  let statusRequests = 0
  const transport = {
    async readRecords() {
      return [replacement]
    },
    async request(_record, request) {
      assert.equal(request.action, "status")
      statusRequests += 1
      throw Object.assign(new Error("replacement socket closed"), { code: "ECONNRESET" })
    },
  }

  // Act
  const waiting = waitForRestarts(transport, [acceptedRow(original)], {
    signal: controller.signal,
    onProgress(progress) {
      progressStatuses.push(progress[0].status)
      if (progress[0].status === "restarting") {
        controller.abort(cancellation)
      }
    },
  })

  // Assert
  await assert.rejects(waiting, (error) => error === cancellation)
  assert.deepEqual(progressStatuses, ["waiting", "restarting"])
  assert.equal(statusRequests, 1)
})

test("when live status disagrees with discovered restart metadata, observation rejects it", async () => {
  // Arrange
  const original = makeRecord(ORIGINAL_ID, 42)
  const replacement = makeRecord(REPLACEMENT_ID, 43, {
    operationId: OPERATION_ID,
    previousInstanceId: original.instanceId,
  })
  let restartAccepted = false
  const transport = {
    async readRecords() {
      return restartAccepted ? [replacement] : [original]
    },
    async request(_record, request) {
      if (request.action === "restart-wrapper") {
        restartAccepted = true
        return { ok: true, data: { state: "accepted", operationId: OPERATION_ID } }
      }
      return {
        ok: true,
        data: liveStatus(replacement, {
          operationId: OPERATION_ID,
          previousInstanceId: "c".repeat(32),
        }),
      }
    },
  }

  // Act
  const accepted = await restartInstances(transport, { instanceId: original.instanceId })
  const rows = await waitForRestarts(transport, accepted)

  // Assert
  assert.equal(rows[0].status, "unknown")
})

test("when observation is cancelled, a pending replacement probe stops and progress is preserved", async () => {
  // Arrange
  const original = makeRecord(ORIGINAL_ID, 42)
  const replacement = makeRecord(REPLACEMENT_ID, 43, {
    operationId: OPERATION_ID,
    previousInstanceId: original.instanceId,
  })
  const controller = new AbortController()
  const cancellation = new Error("cancel status probe")
  const probeStarted = Promise.withResolvers()
  let latestProgress
  const transport = {
    async readRecords() {
      return [replacement]
    },
    request(_record, request, { signal }) {
      assert.equal(request.action, "status")
      probeStarted.resolve()
      return new Promise((_resolve, reject) => {
        signal.addEventListener("abort", () => reject(signal.reason), { once: true })
      })
    },
  }

  // Act
  const waiting = waitForRestarts(transport, [acceptedRow(original)], {
    signal: controller.signal,
    onProgress(progress) {
      latestProgress = progress
    },
  })
  await probeStarted.promise
  controller.abort(cancellation)

  // Assert
  await assert.rejects(waiting, (error) => error === cancellation)
  assert.equal(latestProgress[0].status, "restarting")
})

test("when restart acknowledgements fail or remain unknown, observation does not poll them", async () => {
  // Arrange
  const first = makeRecord(ORIGINAL_ID, 42)
  const second = makeRecord(REPLACEMENT_ID, 43)
  const actions = []
  let recordReads = 0
  const transport = {
    async readRecords() {
      recordReads += 1
      return [first, second]
    },
    async request(record, request) {
      actions.push([record.instanceId, request.action])
      if (record.instanceId === first.instanceId) {
        return { ok: false, error: { code: "NOT_RESTARTABLE", message: "No saved session." } }
      }
      throw Object.assign(new Error("acknowledgement lost"), { code: "ETIMEDOUT" })
    },
  }

  // Act
  const acknowledgements = await restartInstances(transport, { all: true })
  await waitForRestarts(transport, acknowledgements)

  // Assert
  assert.deepEqual(actions, [
    [first.instanceId, "restart-wrapper"],
    [second.instanceId, "restart-wrapper"],
  ])
  assert.equal(recordReads, 1)
})
