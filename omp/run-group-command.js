import { formatRows } from "../cli/client.js"
import { notifyRows, safeTerminalText } from "./command-output.js"
import { runGroupLive } from "./group.js"

export async function runGroupCommand(ctx, command, { scope, launch, keybindings, refresh }) {
  const { action, target, message, isEmergency, values } = command
  let verb = action
  let operands = []
  let onInterrupt
  if (action === "send") {
    verb = values.delivery === "steer" ? "steer" : "send"
    operands = [target, message]
  } else if (action === "restart") {
    operands = isEmergency ? [target, "now"] : [target]
    onInterrupt = (interrupt) =>
      ctx.ui.onTerminalInput((data) => {
        if (!keybindings.matches(data, "app.clear")) return undefined

        interrupt()
        return { consume: true }
      })
    ctx.ui.notify(
      "Requesting group restart. Ctrl-C stops observation, not accepted restarts.",
      "info"
    )
  }

  const { rows, diagnostics } = await runGroupLive(verb, operands, {
    scope,
    cwd: ctx.cwd,
    launch,
    onInterrupt,
  })
  if (rows) {
    notifyRows(ctx, rows, values.json === true, {
      format: (rows) => formatGroupRows(rows, action),
      suggestCleanup: false,
    })
  }
  if (diagnostics) {
    ctx.ui.notify(diagnostics, "warning")
  }

  if (
    action === "list" ||
    rows?.some((row) => row.status === "restarted" || row.status === "exited")
  ) {
    await refresh(scope, ctx.cwd, { force: true })
  }
}

function formatGroupRows(rows, action) {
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

export default runGroupCommand
