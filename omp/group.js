import { execFile, spawn } from "node:child_process"
import { existsSync } from "node:fs"
import path from "node:path"
import { createInterface } from "node:readline"
import { parseArgs } from "node:util"

export const PAIRING_HELP = {
  identity: [
    "Usage: /ompi identity [--profile NAME]",
    "Show this profile's identity or save a public connection card.",
  ],
  join: [
    "Usage: /ompi join WORDS|PATH [--profile NAME]",
    "Quote a card path that contains spaces. Words find only a pending connection.",
  ],
  leave: [
    "Usage: /ompi leave [--profile NAME]",
    "Withdraw this profile permanently without closing its local sessions.",
  ],
  revoke: [
    "Usage: /ompi revoke WORDS [--profile NAME]",
    "Permanently withdraw a member as group administrator.",
  ],
}

const WORDS = /^[a-z]+(?:-[a-z]+){4}$/
const INSTANCE_ID = /^[a-f0-9]{32}$/
const COMPLETION_TIMEOUT = 3_000
const START_TIMEOUT = 15_000
const MAX_OUTPUT = 8 * 1024 * 1024
const INSTALL_HELP = "Install or update the native ompi helper to use private-group control."
const OBSERVATION_STOPPED =
  "Restart observation stopped. Accepted requests can still restart; check /ompi list for results."

export function parsePairingArguments(args) {
  const first = /^\s*(\S+)/.exec(args)
  const operation = first?.[1]
  if (!Object.hasOwn(PAIRING_HELP, operation)) return undefined

  // Quotes delimit a single argument. Everything inside is literal, not shell syntax.
  const tokens = []
  let remaining = args.slice(first[0].length).trimStart()
  while (remaining) {
    const word = /^(?:"([^"]*)"|'([^']*)'|([^\s'"]+))(?=\s|$)/.exec(remaining)
    if (!word) throw new Error(PAIRING_HELP[operation][0])
    tokens.push(word[1] ?? word[2] ?? word[3])
    remaining = remaining.slice(word[0].length).trimStart()
  }

  const { values, positionals } = parseArgs({
    args: tokens,
    options: {
      profile: { type: "string" },
      help: { type: "boolean", short: "h" },
    },
    allowPositionals: true,
  })
  if (values.help) return { action: "help", helpTarget: operation }

  const needsOperand = operation === "join" || operation === "revoke"
  if (positionals.length !== Number(needsOperand) || (needsOperand && !positionals[0])) {
    throw new Error(PAIRING_HELP[operation][0])
  }
  return { action: "pair", operation, target: positionals[0], values }
}

export function hasControlGroup(scope) {
  // Missing membership state for an existing key must not turn a group restart into a local one.
  const directory = path.join(scope.agentDir, "ompi-control", scope.id)
  return (
    existsSync(path.join(directory, "state.json")) ||
    existsSync(path.join(directory, "identity.json"))
  )
}

function nativeInvocation(scope, cwd, launch) {
  const executable = launch?.native?.executable
  return {
    executable: typeof executable === "string" && path.isAbsolute(executable) ? executable : "ompi",
    options: {
      cwd,
      env: {
        ...process.env,
        PI_CONFIG_DIR: scope.configRoot,
        ...(scope.profile === "default" ? { PI_CODING_AGENT_DIR: scope.agentDir } : {}),
        // The slash command records its own usage.
        OMPI_USAGE: "0",
      },
    },
    args(verb, operands) {
      return ["control", verb, "--profile", scope.profile, ...operands]
    },
  }
}

function safePrompt(text) {
  return text.replace(
    // eslint-disable-next-line no-control-regex -- Preserve line breaks, not terminal escapes.
    /[\u0000-\u0009\u000b-\u001f\u007f-\u009f]/g,
    (character) => `\\u${character.charCodeAt(0).toString(16).padStart(4, "0")}`
  )
}

function helperError(error, stderr, operation) {
  if (
    ["ENOENT", "EACCES", "ENOEXEC"].includes(error?.code) ||
    /use ['‘]ompi control help|unknown (?:command|action)|flag provided but not defined/i.test(
      stderr
    )
  ) {
    return new Error(INSTALL_HELP)
  }
  return new Error(safePrompt(stderr.trim()) || `Native ompi did not complete ${operation}.`)
}

function runNative(verb, operands, { scope, cwd, launch, timeout, onInterrupt }) {
  const invocation = nativeInvocation(scope, cwd, launch)
  return new Promise((resolve) => {
    let interrupted = false
    const child = execFile(
      invocation.executable,
      invocation.args(verb, operands),
      { ...invocation.options, timeout, maxBuffer: MAX_OUTPUT },
      (error, stdout, stderr) => {
        stopListening?.()
        resolve({ error, stdout, stderr, interrupted })
      }
    )
    const stopListening = onInterrupt?.(() => {
      if (!interrupted) interrupted = child.kill("SIGINT")
    })
  })
}

export async function startControlGroup(scope, cwd, launch) {
  if (!hasControlGroup(scope)) return

  const { error, stdout, stderr } = await runNative("_group-start", [], {
    scope,
    cwd,
    launch,
    timeout: START_TIMEOUT,
  })
  if (error) throw helperError(error, stderr, "group startup")
  if (stdout.trim()) throw new Error(INSTALL_HELP)
}

export async function readGroupCompletions(scope, cwd, launch) {
  const { error, stdout, stderr } = await runNative("_group-complete", [], {
    scope,
    cwd,
    launch,
    timeout: COMPLETION_TIMEOUT,
  })
  if (error) throw helperError(error, stderr, "group completion")

  const values = JSON.parse(stdout)
  function matches(items, pattern) {
    return (items ?? []).filter((item) => typeof item === "string" && pattern.test(item))
  }
  return {
    linked: values.linked === true,
    pending: matches(values.pending, WORDS),
    members: matches(values.members, WORDS),
    targets: matches(values.targets, INSTANCE_ID),
  }
}

export async function runGroupLive(verb, operands, options) {
  // Older helpers must reject this flag instead of silently routing a group command locally.
  const { error, stdout, stderr, interrupted } = await runNative(
    verb,
    ["--json", "--group-aware", ...operands],
    options
  )
  const diagnostics = safePrompt(stderr.trim()) || (interrupted ? OBSERVATION_STOPPED : "")
  if (stdout.trim()) {
    try {
      const result = JSON.parse(stdout)
      const rows = Array.isArray(result) ? result : [result]
      if (rows.every((row) => typeof row?.status === "string")) {
        // Partial coverage and refusals can produce valid rows and a nonzero exit status.
        return { rows, diagnostics }
      }
    } catch {
      // A helper that does not speak this protocol must not be retried locally.
    }
  }
  if (interrupted) return { diagnostics }

  throw helperError(error, stderr, verb)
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
        if (!line) rows.push("")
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

async function promptUser(ctx, { kind, text }, signal) {
  const message = safePrompt(text)
  if (kind === "info") {
    await showPairingInfo(ctx, message)
    return
  }
  if (kind === "confirm") {
    return (
      (await ctx.ui.confirm("ompi Private Group", message, { signal, initialIndex: 1 })) === true
    )
  }
  if (kind === "input" || kind === "secret") {
    return (await ctx.ui.input(message, undefined, { signal, secret: kind === "secret" })) ?? null
  }
  throw new Error("Native ompi sent an unsupported pairing prompt. " + INSTALL_HELP)
}

export async function runGroupPairing(ctx, operation, target, scope, launch) {
  const invocation = nativeInvocation(scope, ctx.cwd, launch)
  const operands = ["--ui"]
  if (target !== undefined) operands.push("--", target)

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
