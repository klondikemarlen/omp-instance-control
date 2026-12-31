import { formatRows } from "../cli/client.js"
import { safeTerminalText } from "./command-output.js"

export function formatGroupRows(rows, action) {
  const groups = new Map()
  const sections = []

  for (const row of rows) {
    const instanceId = row.instanceId ?? row.record?.instanceId
    const detail = formatGroupRow(row, instanceId)
    if (!row.member && !instanceId) {
      sections.push([detail])
      continue
    }

    const member = row.member || ""
    let group = groups.get(member)
    if (!group) {
      const heading = formatMemberHeading(row, action)
      group = [heading]
      groups.set(member, group)
      sections.push(group)
    }

    group.push(`  ${detail}`)
  }

  return sections.map((lines) => lines.join("\n")).join("\n")
}

function formatMemberHeading(row, action) {
  if (!row.member) return "Local"
  if (!row.memberName) return safeTerminalText(row.member)

  const name = safeTerminalText(row.memberName)
  if (action === "list" && row.memberName !== row.member) {
    return `${name} (${safeTerminalText(row.member)})`
  }

  return name
}

function formatGroupRow(row, instanceId) {
  let detail
  if (!instanceId && row.status === "unreachable" && row.member && row.member !== "group") {
    detail = "unreachable (launch count unknown)"
  } else if (!instanceId) {
    let status = row.status
    if (status === "empty") {
      status = "online (no participating sessions)"
    }
    detail = [status, row.error].filter(Boolean).map(safeTerminalText).join("  ")
  } else if (row.status === "submitted" && row.data) {
    detail = `${safeTerminalText(instanceId)} submitted ${safeTerminalText(row.data.messageId)} ${safeTerminalText(row.data.delivery)}`
  } else {
    detail = formatRows([row])
  }

  if (!row.batch) return detail

  return [detail, safeTerminalText(row.batch)].filter(Boolean).join("  ")
}

export default formatGroupRows
