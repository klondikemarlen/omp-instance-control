import { notifyRows } from "./command-output.js"
import { formatGroupRows } from "./group-output.js"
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

export default runGroupCommand
