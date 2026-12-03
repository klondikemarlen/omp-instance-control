import assert from "node:assert/strict"
import test from "node:test"

import {
  formatListRows,
  formatRows,
  listInstances,
  restartInstances,
  sendMessage,
} from "../../cli/client.js"

const first = { instanceId: "a".repeat(32), pid: 10, cwd: "/one\npath" }
const second = { instanceId: "b".repeat(32), pid: 11, cwd: "/two" }

function transport(records, request) {
  return {
    async readRecords() {
      return records
    },
    request,
  }
}

test("when sending to an ambiguous prefix, no message request is dispatched", async () => {
  // Arrange
  const client = transport(
    [first, { ...second, instanceId: "a".repeat(32).slice(0, 1) + "b".repeat(31) }],
    async () => assert.fail("ambiguous targets must not receive messages")
  )

  // Act / Assert
  assert.equal(
    (await sendMessage(client, { instanceId: "a", text: "hello" }))[0].errorCode,
    "AMBIGUOUS_INSTANCE"
  )
})

test("when sending to a unique prefix, one request preserves literal text and delivery", async () => {
  // Arrange
  const sent = []
  const client = transport([first], async (record, request) => {
    sent.push({ id: record.instanceId, request })
    return {
      ok: true,
      data: { state: "submitted", messageId: request.requestId, delivery: "steer" },
    }
  })
  const text = "--json\n雪 and spaces "

  // Act
  const rows = await sendMessage(client, {
    instanceId: first.instanceId.slice(0, 8),
    text,
    delivery: "steer",
  })

  // Assert
  assert.equal(sent.length, 1)
  assert.equal(sent[0].request.message.text, text)
  assert.equal(sent[0].request.message.delivery, "steer")
  assert.equal(rows[0].status, "submitted")
})

test("when a submission acknowledgement is lost or mismatched, delivery stays unknown without retry", async () => {
  // Arrange
  for (const acknowledgement of [
    null,
    { state: "submitted", messageId: "different", delivery: "followUp" },
  ]) {
    let sends = 0
    const client = transport([first], async () => {
      sends++
      if (acknowledgement === null) throw new Error("response lost")
      return { ok: true, data: acknowledgement }
    })

    // Act
    const [row] = await sendMessage(client, { instanceId: "a", text: "hello" })

    // Assert
    assert.equal(row.status, "unknown")
    assert.equal(sends, 1)
  }
})

test("when the selected instance is absent, restart fails without dispatching a request", async () => {
  // Arrange
  const target = transport([first], async () => assert.fail("must not send a request"))

  // Act / Assert
  assert.deepEqual(await restartInstances(target, { instanceId: second.instanceId }), [
    { instanceId: second.instanceId, status: "failed", error: "No matching instance found." },
  ])
})

test("when one instance is selected, restart dispatches only to that snapshot member", async () => {
  // Arrange
  const sent = []
  const client = transport([first, second], async (record, request) => {
    sent.push([record.instanceId, request.action])
    return {
      ok: true,
      data: { state: "accepted", message: "Settlement deferred." },
    }
  })

  // Act
  const result = await restartInstances(client, { instanceId: second.instanceId })

  // Assert
  assert.deepEqual(sent, [[second.instanceId, "restart-wrapper"]])
  assert.equal(result[0].status, "accepted")
  assert.equal(result[0].instanceId, second.instanceId)
})

test("when a unique ID prefix is selected, restart dispatches the full snapshot ID", async () => {
  // Arrange
  const record = { ...first, instanceId: "906e493e".padEnd(32, "0") }
  const client = transport([record, second], async (selectedRecord, request) => {
    assert.equal(selectedRecord.instanceId, record.instanceId)
    assert.equal(request.instanceId, record.instanceId)
    return { ok: true, data: { state: "accepted" } }
  })

  // Act
  const rows = await restartInstances(client, { instanceId: "906e493e" })

  // Assert
  assert.equal(rows[0].instanceId, record.instanceId)
  assert.equal(rows[0].status, "accepted")
})

test("when an ID prefix matches multiple records, restart rejects without dispatching", async () => {
  // Arrange
  const stale = { ...first, instanceId: "ab".padEnd(32, "1") }
  const live = { ...second, instanceId: "ab".padEnd(32, "2") }
  const client = transport([stale, live], async () => assert.fail("must not send a request"))

  // Act
  const rows = await restartInstances(client, { instanceId: "ab" })

  // Assert
  assert.deepEqual(rows, [
    {
      instanceId: "ab",
      status: "failed",
      errorCode: "AMBIGUOUS_INSTANCE",
      error: "Instance ID prefix matches multiple instances; use a longer ID.",
    },
  ])
})

test("when a longer prefix selects one of several instances, restart uses its full ID", async () => {
  // Arrange
  const selected = { ...first, instanceId: "abcdef".padEnd(32, "0") }
  const other = { ...second, instanceId: "abc999".padEnd(32, "0") }
  let dispatched
  const client = transport([selected, other], async (record) => {
    dispatched = record.instanceId
    return { ok: true, data: { state: "accepted" } }
  })

  // Act
  const rows = await restartInstances(client, { instanceId: "abcd" })

  // Assert
  assert.equal(dispatched, selected.instanceId)
  assert.equal(rows[0].instanceId, selected.instanceId)
})

test("when broadcasting, rejection remains distinct from an inconclusive acknowledgement", async () => {
  // Arrange
  const sent = []
  const client = transport([first, second], async (record, request) => {
    sent.push([record.instanceId, request.action])
    if (record.instanceId === first.instanceId) {
      return {
        ok: false,
        error: { code: "WRAPPER_RESTART_UNAVAILABLE", message: "Start a fresh ompi launcher." },
      }
    }
    throw Object.assign(new Error("response timed out"), { code: "ETIMEDOUT", ambiguous: true })
  })

  // Act
  const rows = await restartInstances(client, { all: true })

  // Assert
  assert.equal(rows[0].status, "failed")
  assert.equal(rows[0].errorCode, "WRAPPER_RESTART_UNAVAILABLE")
  assert.equal(rows[1].status, "unknown")
  assert.deepEqual(sent, [
    [first.instanceId, "restart-wrapper"],
    [second.instanceId, "restart-wrapper"],
  ])
})

test("when emergency restart cannot be acknowledged, it never retries as a graceful restart", async () => {
  // Arrange
  const actions = []
  const client = transport([first, second], async (record, request) => {
    actions.push(request.action)
    if (record.instanceId === first.instanceId) {
      return {
        ok: false,
        error: {
          code: "EMERGENCY_RESTART_UNAVAILABLE",
          message: "Start a fresh ompi launcher.",
        },
      }
    }
    return {
      ok: true,
      data: {
        state: "accepted",
        operationId: "an-unrelated-operation",
      },
    }
  })

  // Act
  const rows = await restartInstances(client, {
    all: true,
    isEmergency: true,
  })

  // Assert
  assert.equal(rows[0].status, "failed")
  assert.equal(rows[0].errorCode, "EMERGENCY_RESTART_UNAVAILABLE")
  assert.equal(rows[1].status, "unknown")
  assert.match(rows[1].error, /acknowledgement did not match/)
  assert.deepEqual(actions, ["restart-now", "restart-now"])
})

test("when restart fails, output identifies its project without injecting terminal controls", async () => {
  // Arrange
  const client = transport([first], async () => {
    throw Object.assign(new Error("socket disappeared"), { code: "ECONNREFUSED" })
  })

  // Act
  const rows = await restartInstances(client, { all: true })

  // Assert
  assert.match(formatRows(rows), /unreachable.*one\\u000apath/)
})

test("when listing a vanished endpoint, its outcome remains distinct from a live instance", async () => {
  // Arrange
  const client = transport([first, second], async (record) => {
    if (record.instanceId === first.instanceId) {
      throw Object.assign(new Error("socket disappeared"), { code: "ECONNREFUSED" })
    }
    return { ok: true, data: { state: "running" } }
  })

  // Act
  const rows = await listInstances(client)

  // Assert
  assert.deepEqual(
    rows.map((row) => row.status),
    ["unreachable", "online"]
  )
  assert.equal(
    formatListRows(rows),
    "/one\\u000apath\n  aaaaaaaaaaaa  unreachable  OMP unknown  endpoint unavailable\n/two\n  bbbbbbbbbbbb  running  OMP unknown"
  )
})

test("when status includes loaded Send Context metadata, list JSON retains it but the compact rows omit it", async () => {
  // Arrange
  const client = transport([first, second], async (record) => {
    let data
    if (record.instanceId === first.instanceId) {
      data = { state: "running", sendContext: { version: "2.8.0", protocolVersion: 1 } }
    } else {
      data = { state: "running", sendContext: null }
    }
    return { ok: true, data }
  })

  // Act
  const rows = await listInstances(client)

  // Assert
  assert.deepEqual(
    rows.map((row) => row.data.sendContext),
    [{ version: "2.8.0", protocolVersion: 1 }, null]
  )
  assert.equal(
    formatListRows(rows),
    "/one\\u000apath\n  aaaaaaaaaaaa  running  OMP unknown\n/two\n  bbbbbbbbbbbb  running  OMP unknown"
  )
  assert.equal(Object.hasOwn(rows[0], "sendContext"), false)
  assert.equal(JSON.parse(JSON.stringify(rows))[1].data.sendContext, null)
})

test("when older status data omits optional metadata, listing leaves it absent", async () => {
  // Arrange
  const client = transport([first], async () => ({ ok: true, data: { state: "running" } }))

  // Act
  const rows = await listInstances(client)

  // Assert
  assert.equal(Object.hasOwn(rows[0].data, "sendContext"), false)
  assert.equal(formatListRows(rows), "/one\\u000apath\n  aaaaaaaaaaaa  running  OMP unknown")
  assert.deepEqual(JSON.parse(JSON.stringify(rows))[0].data, { state: "running" })
})

test("when project folders have the same name, list headings distinguish their full paths", () => {
  // Arrange
  const rows = [
    {
      status: "online",
      record: first,
      data: {
        cwd: "/😀/team/project",
        sessionTitle: null,
      },
    },
    {
      status: "online",
      record: second,
      data: {
        cwd: "/\ue000/team/project",
        sessionTitle: "First topic",
      },
    },
    {
      status: "online",
      instanceId: "c".repeat(32),
      data: {
        cwd: "/\ue000/team/project",
        state: "restart-requested",
        sessionTitle: "Second topic",
        lastRestart: {
          status: "completed",
        },
      },
    },
  ]

  // Act / Assert
  assert.deepEqual(formatListRows(rows).split("\n"), [
    "/\ue000/team/project",
    "  bbbbbbbbbbbb  online  OMP unknown  First topic",
    "  cccccccccccc  restart pending  OMP unknown  Second topic",
    "/😀/team/project",
    "  aaaaaaaaaaaa  online  OMP unknown",
  ])
})

test("when a project is at or below home, only the home directory prefix is abbreviated", (t) => {
  // Arrange
  const previousHome = process.env.HOME
  process.env.HOME = "/home/ompi-user/"
  t.after(() => {
    if (previousHome === undefined) {
      delete process.env.HOME
    } else {
      process.env.HOME = previousHome
    }
  })
  const rows = [
    {
      instanceId: "a".repeat(32),
      status: "online",
      data: {
        cwd: "/home/ompi-user",
      },
    },
    {
      instanceId: "b".repeat(32),
      status: "online",
      data: {
        cwd: "/home/ompi-user/work/project",
      },
    },
    {
      instanceId: "c".repeat(32),
      status: "online",
      data: {
        cwd: "/home/ompi-user-other/work/project",
      },
    },
  ]

  // Act / Assert
  assert.deepEqual(formatListRows(rows).split("\n"), [
    "~",
    "  aaaaaaaaaaaa  online  OMP unknown",
    "/home/ompi-user-other/work/project",
    "  cccccccccccc  online  OMP unknown",
    "~/work/project",
    "  bbbbbbbbbbbb  online  OMP unknown",
  ])
})
