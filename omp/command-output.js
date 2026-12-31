import { formatRows } from "../cli/client.js"

export function notifyRows(ctx, rows, json, { format = formatRows, suggestCleanup = true } = {}) {
  const hasFailure = rows.some((row) =>
    ["blocked", "failed", "unknown", "unreachable", "restarting", "waiting"].includes(row.status)
  )
  const level = hasFailure ? "warning" : "info"
  if (json) {
    ctx.ui.notify(JSON.stringify(rows), level)
    return
  }

  const summary = outcomeSummary(rows)
  const details = format(rows)
  const lines = [summary, details]
  if (suggestCleanup && rows.some((row) => row.status === "unreachable")) {
    lines.push("Unreachable registrations may be stale. Run /ompi cleanup for safe cleanup.")
  }

  ctx.ui.notify(lines.filter(Boolean).join("\n"), level)
}

export function outcomeSummary(rows) {
  if (rows.length === 0) {
    return "No participating instances in this scope."
  }

  const counts = new Map()
  for (const row of rows) {
    const label = row.status === "online" ? "reachable" : row.status
    counts.set(label, (counts.get(label) ?? 0) + 1)
  }

  return [...counts].map(([label, count]) => `${count} ${label}`).join(", ")
}

export function safeTerminalText(value) {
  return String(value).replace(
    // eslint-disable-next-line no-control-regex -- Escape untrusted terminal control bytes.
    /[\u0000-\u001f\u007f-\u009f]/g,
    (character) => `\\u${character.charCodeAt(0).toString(16).padStart(4, "0")}`
  )
}
