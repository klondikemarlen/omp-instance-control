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
    notifyRows(ctx, rows, values.json === true, { format: formatGroupRows, suggestCleanup: false })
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

function formatGroupRows(rows) {
  return rows
    .map((row) => {
      const member = row.member ? safeTerminalText(row.member) : ""
      const instanceId = row.instanceId ?? row.record?.instanceId
      let detail
      if (!instanceId) {
        const status = row.status === "empty" ? "online (no participating sessions)" : row.status
        detail = [status, row.error].filter(Boolean).map(safeTerminalText).join("  ")
      } else if (row.status === "submitted" && row.data) {
        detail = `${safeTerminalText(instanceId)} submitted ${safeTerminalText(row.data.messageId)} ${safeTerminalText(row.data.delivery)}`
      } else {
        detail = formatRows([row])
      }

      const batch = row.batch && safeTerminalText(row.batch)
      return [member, detail, batch].filter(Boolean).join("  ")
    })
    .join("\n")
}

export default runGroupCommand
