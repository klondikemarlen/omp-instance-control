import { spawn } from "node:child_process"
import { createInterface } from "node:readline"

import { helperError, INSTALL_HELP, nativeInvocation, safePrompt } from "./group-native.js"

export async function runGroupPairing(ctx, operation, target, scope, launch, keybindings) {
  const invocation = nativeInvocation(scope, ctx.cwd, launch)
  const operands = ["--ui"]
  if (target !== undefined) {
    operands.push("--", target)
  }

  const child = spawn(
    invocation.executable,
    invocation.args(operation, operands),
    invocation.options
  )
  const dialog = new AbortController()
  const closed = Promise.withResolvers()
  let interrupted = false
  let reviewing = false
  let stderr = ""
  let spawnError
  child.stderr.setEncoding("utf8")
  child.stderr.on("data", (chunk) => {
    stderr = (stderr + chunk).slice(-16_384)
  })
  child.once("error", (error) => {
    spawnError = error
  })
  child.once("close", (code) => {
    dialog.abort()
    closed.resolve(code)
  })
  // stdin can close while a dialog is displayed; the process result owns that error.
  child.stdin.on("error", () => {})

  const lines = createInterface({ input: child.stdout, crlfDelay: Infinity })
  let stopListening
  try {
    if (operation === "join") {
      stopListening = ctx.ui.onTerminalInput((data) => {
        if (reviewing || dialog.signal.aborted) return undefined
        if (data !== "\u0003" && !keybindings.matches(data, "app.clear")) return undefined

        if (!interrupted) {
          interrupted = child.kill("SIGINT")
        }
        return { consume: true }
      })
    }
    for await (const line of lines) {
      let prompt
      try {
        prompt = JSON.parse(line)
      } catch {
        throw new Error("Native ompi sent an invalid pairing prompt. " + INSTALL_HELP)
      }
      if (typeof prompt?.text !== "string") {
        throw new Error("Native ompi sent an invalid pairing prompt. " + INSTALL_HELP)
      }
      if (interrupted) break
      reviewing = prompt.kind === "info" || prompt.kind === "confirm"
      const response = await promptUser(ctx, prompt, dialog.signal)
      reviewing = false
      if (response !== undefined && !dialog.signal.aborted) {
        child.stdin.write(`${JSON.stringify(response)}\n`)
      }
    }
    const code = await closed.promise
    if (code === 0) return
    if (interrupted) {
      ctx.ui.notify(safePrompt(stderr.trim()) || "Join interrupted.", "info")
      return
    }
    throw helperError(spawnError, stderr, operation)
  } finally {
    stopListening?.()
    lines.close()
    if (!dialog.signal.aborted) {
      child.kill()
      await closed.promise
    }
  }
}

async function promptUser(ctx, { kind, text }, signal) {
  const message = safePrompt(text)
  if (kind === "info") {
    await showPairingInfo(ctx, message)
    return
  }
  if (kind === "waiting") {
    ctx.ui.notify(`${message}\nPress Ctrl-C to cancel.`, "info")
    return
  }
  if (kind === "confirm") {
    // OMP clips confirmation lines to the frame. Never hide part of a key or a consent warning.
    const width = Math.max(1, (process.stdout.columns ?? 80) - 4)
    let review = message
    if (message.length > width) {
      review = globalThis.Bun.wrapAnsi(message, width, { hard: true, trim: false })
    }

    return (
      (await ctx.ui.confirm("ompi Private Group", review, { signal, initialIndex: 1 })) === true
    )
  }
  throw new Error("Native ompi sent an unsupported pairing prompt. " + INSTALL_HELP)
}

async function showPairingInfo(ctx, message) {
  const lines = [
    "ompi Private Group",
    "",
    ...message.split("\n"),
    "",
    "Enter or Escape to continue.",
  ]
  await ctx.ui.custom((_ui, _theme, keybindings, done) => ({
    render(width) {
      const rows = []
      const columns = Math.max(1, width)
      for (const line of lines) {
        if (!line) {
          rows.push("")
        }
        for (let offset = 0; offset < line.length; offset += columns) {
          rows.push(line.slice(offset, offset + columns))
        }
      }
      return rows
    },
    handleInput(data) {
      // Rows receive raw terminal bytes, including on hosts whose key matcher expects events.
      if (
        data === "\r" ||
        data === "\x1b" ||
        keybindings.matches(data, "tui.select.confirm") ||
        keybindings.matches(data, "tui.select.cancel")
      ) {
        done()
      }
    },
  }))
}

export default runGroupPairing
