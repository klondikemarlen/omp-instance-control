import { createMessageRequest, createRequest, ProtocolError } from "../protocol/index.js"

const UNREACHABLE_CODES = new Set(["ENOENT", "ECONNREFUSED"])

export async function listInstances(transport) {
  const records = await transport.readRecords()
  return Promise.all(
    records.map(async (record) => {
      try {
        const response = await transport.request(record, createRequest(record.instanceId, "status"))
        if (!response.ok) {
          return {
            record,
            status: "failed",
            error: response.error.message,
            errorCode: response.error.code,
          }
        }
        return {
          record,
          status: "online",
          data: response.data,
        }
      } catch (error) {
        return {
          record,
          status: UNREACHABLE_CODES.has(error.code)
            ? "unreachable"
            : error instanceof ProtocolError
              ? "failed"
              : "unknown",
          error: error.message,
        }
      }
    })
  )
}

export async function restartInstances(
  transport,
  { all = false, instanceId, isEmergency = false } = {}
) {
  if (all === Boolean(instanceId)) {
    throw new TypeError("Choose one restart target: an instance ID or all.")
  }

  const records = await transport.readRecords()
  const selected = all
    ? records
    : records.filter((record) => record.instanceId.startsWith(instanceId))

  if (selected.length === 0) {
    return [{ instanceId, status: "failed", error: "No matching instance found." }]
  }

  if (!all && selected.length > 1) {
    return [
      {
        instanceId,
        status: "failed",
        errorCode: "AMBIGUOUS_INSTANCE",
        error: "Instance ID prefix matches multiple instances; use a longer ID.",
      },
    ]
  }

  const action = isEmergency ? "restart-now" : "restart-wrapper"

  return Promise.all(
    selected.map(async (record) => {
      try {
        const request = createRequest(record.instanceId, action)
        const response = await transport.request(record, request)
        if (!response.ok) {
          return {
            record,
            instanceId: record.instanceId,
            status: "failed",
            error: response.error.message,
            errorCode: response.error.code,
          }
        }
        if (
          isEmergency &&
          (response.data?.state !== "accepted" || response.data.operationId !== request.requestId)
        ) {
          return {
            record,
            instanceId: record.instanceId,
            status: "unknown",
            error: "Emergency restart acknowledgement did not match the request.",
          }
        }
        return {
          record,
          instanceId: record.instanceId,
          status: "accepted",
          data: response.data,
        }
      } catch (error) {
        const status = UNREACHABLE_CODES.has(error.code)
          ? "unreachable"
          : error instanceof ProtocolError
            ? "failed"
            : "unknown"
        return { record, instanceId: record.instanceId, status, error: error.message }
      }
    })
  )
}

export async function sendMessage(transport, { instanceId, text, delivery = "followUp" } = {}) {
  if (typeof instanceId !== "string" || !/^[a-f0-9]{1,32}$/.test(instanceId)) {
    throw new TypeError(
      "Send requires one 1-32 character lowercase hexadecimal instance ID prefix."
    )
  }
  const records = await transport.readRecords()
  const selected = records.filter((record) => record.instanceId.startsWith(instanceId))

  if (selected.length === 0) {
    return [{ instanceId, status: "failed", error: "No matching instance found." }]
  }
  if (selected.length > 1) {
    return [
      {
        instanceId,
        status: "failed",
        errorCode: "AMBIGUOUS_INSTANCE",
        error: "Instance ID prefix matches multiple instances; use a longer ID.",
      },
    ]
  }

  const [record] = selected
  try {
    const request = createMessageRequest(record.instanceId, text, delivery)
    const response = await transport.request(record, request)
    if (!response.ok) {
      return [
        {
          record,
          instanceId: record.instanceId,
          status: "failed",
          error: response.error.message,
          errorCode: response.error.code,
        },
      ]
    }
    if (
      response.data?.state !== "submitted" ||
      response.data.messageId !== request.requestId ||
      response.data.delivery !== delivery
    ) {
      return [
        {
          record,
          instanceId: record.instanceId,
          status: "unknown",
          error: "Message submission acknowledgement did not match the request.",
        },
      ]
    }
    return [
      {
        record,
        instanceId: record.instanceId,
        status: "submitted",
        data: response.data,
      },
    ]
  } catch (error) {
    const status = UNREACHABLE_CODES.has(error.code)
      ? "unreachable"
      : error instanceof ProtocolError
        ? "failed"
        : "unknown"
    return [{ record, instanceId: record.instanceId, status, error: error.message }]
  }
}

function safeText(value) {
  return String(value).replace(
    // eslint-disable-next-line no-control-regex -- Escape untrusted terminal control bytes.
    /[\u0000-\u001f\u007f-\u009f]/g,
    (character) => `\\u${character.charCodeAt(0).toString(16).padStart(4, "0")}`
  )
}

function compactProjectPath(value) {
  const parts = value.split("/").filter(Boolean)
  if (parts.length <= 2) {
    return value
  }

  return `.../${parts.slice(-2).join("/")}`
}

function listProjectHeading(cwd, homeDirectory) {
  if (!cwd) {
    return "unknown project"
  }
  if (!homeDirectory) {
    return cwd
  }

  const home = homeDirectory.replace(/\/+$/, "") || "/"
  if (cwd === home) {
    return "~"
  }
  const homePrefix = home === "/" ? home : `${home}/`
  if (cwd.startsWith(homePrefix)) {
    return `~/${cwd.slice(homePrefix.length)}`
  }
  return cwd
}

function errorSummary(row) {
  if (row.status !== "unreachable") {
    return row.error ?? ""
  }

  if (row.error?.includes("connect ENOENT") || row.error?.endsWith("no such file or directory")) {
    return "socket missing"
  }

  if (row.error?.includes("connect ECONNREFUSED") || row.error?.endsWith("connection refused")) {
    return "connection refused"
  }

  return "endpoint unavailable"
}

function instanceRowParts(row) {
  const instanceId = row.instanceId || row.record?.instanceId || "unknown"
  const id = instanceId.length === 32 ? instanceId.slice(0, 12) : instanceId
  let state = row.status === "online" ? row.data?.state || row.status : row.status
  if (state === "restart-requested") {
    state = "restart pending"
  } else if (state === "exited") {
    state = "Exited"
  }
  return [id, state]
}

export function formatRows(rows) {
  return rows
    .map((row) => {
      const parts = instanceRowParts(row)
      const currentCwd = row.data?.cwd || row.record?.cwd
      if (currentCwd) {
        parts.push(compactProjectPath(currentCwd))
      }

      const error = errorSummary(row)
      if (error) {
        parts.push(error)
      }

      return parts.map(safeText).join("  ")
    })
    .join("\n")
}

export function formatListRows(rows) {
  const byCwd = new Map()
  for (const row of rows) {
    const cwd = row.data?.cwd || row.record?.cwd || ""
    let project = byCwd.get(cwd)
    if (!project) {
      const sortKey = Buffer.from(cwd)
      project = {
        cwd,
        sortKey,
        rows: [],
      }
      byCwd.set(cwd, project)
    }
    project.rows.push(row)
  }

  const lines = []
  const homeDirectory = process.env.HOME
  // Match Go's bytewise path order, including for non-ASCII directory names.
  const projects = [...byCwd.values()].sort((a, b) => Buffer.compare(a.sortKey, b.sortKey))
  for (const { cwd, rows: projectRows } of projects) {
    const heading = listProjectHeading(cwd, homeDirectory)
    lines.push(safeText(heading))
    for (const row of projectRows) {
      const parts = instanceRowParts(row)
      let ompVersion = "unknown"
      const reportedVersion = row.data?.ompVersion
      if (
        row.status === "online" &&
        typeof reportedVersion === "string" &&
        reportedVersion.trim()
      ) {
        ompVersion = reportedVersion
      }
      parts.push(`OMP ${ompVersion}`)

      const sessionTitle = row.data?.sessionTitle
      if (row.status !== "online") {
        const error = errorSummary(row)
        if (error) {
          parts.push(error)
        }
      } else if (typeof sessionTitle === "string" && /\P{White_Space}/u.test(sessionTitle)) {
        parts.push(sessionTitle)
      }
      lines.push(`  ${parts.map(safeText).join("  ")}`)
    }
  }
  return lines.join("\n")
}
