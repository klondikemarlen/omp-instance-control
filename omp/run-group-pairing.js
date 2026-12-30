import { spawn } from "node:child_process"
import { createInterface } from "node:readline"

import { helperError, INSTALL_HELP, nativeInvocation, safePrompt } from "./group-native.js"

export async function runGroupPairing(ctx, operation, target, scope, launch) {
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
  try {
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
      const response = await promptUser(ctx, prompt, dialog.signal)
      if (response !== undefined && !dialog.signal.aborted) {
        child.stdin.write(`${JSON.stringify(response)}\n`)
      }
    }
  } catch (error) {
    child.kill()
    throw error
  }

  if ((await closed.promise) !== 0) throw helperError(spawnError, stderr, operation)
}

async function promptUser(ctx, { kind, text }, signal) {
  const message = safePrompt(text)
  if (kind === "info") {
    await showPairingInfo(ctx, message)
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
  if (kind === "input" || kind === "secret") {
    return (await ctx.ui.input(message, undefined, { signal, secret: kind === "secret" })) ?? null
  }
  throw new Error("Native ompi sent an unsupported pairing prompt. " + INSTALL_HELP)
}

async function showPairingInfo(ctx, message) {
  // A one-use code stays in the local view, not in notices, dialog status, or collab prompts.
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
