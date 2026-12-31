import { parseArgs } from "node:util"

import { normalizePRResumeURL } from "../linux/pr-resume.js"
import { validateRestoreName } from "../linux/restore.js"
import { RESUME_HELP } from "./pr-resume.js"

export const PAIRING_HELP = {
  identity: [
    "Usage: /ompi identity",
    "Show the active profile's fingerprint, public key and private route.",
  ],
  join: [
    "Usage: /ompi join USER@HOST [--profile NAME]",
    "Run join on both sides, each naming the other side's USER@HOST.",
    "The first side waits up to 15 minutes. Only the two operators confirm the same combined roster.",
    "Any member can pair. Merging rosters requires all member services to be reachable.",
    "An authenticated reciprocal join of already-connected profiles succeeds unchanged.",
    "Remote joins require strict noninteractive SSH in both directions.",
  ],
  leave: [
    "Usage: /ompi leave [--profile NAME]",
    "Confirm withdrawal of this profile without closing its local sessions.",
    "All services, including yours, must be reachable. Returning requires fresh pairing.",
  ],
  revoke: [
    "Usage: /ompi revoke WORDS [--profile NAME]",
    "Confirm withdrawal of any other member by its fingerprint from list, even if it is offline.",
    "All remaining services must be reachable. Returning requires fresh pairing.",
  ],
}

export const COMMAND = "ompi"
export const ACTION_COMPLETIONS = [
  "list",
  "restart",
  "send",
  "steer",
  "cleanup",
  "restore",
  "resume",
  "take-over",
  ...Object.keys(PAIRING_HELP),
]
export const RETIRED_RESTORE_IMPORT = "import-legacy"
export const RESTORE_OPERATIONS = [
  "list",
  "history",
  "checkpoint",
  "export",
  "slot",
  "from",
  "save",
  "name",
]
export const RESTART_TARGET = /^(?:all|[a-f0-9]{1,32})$/
export const SEND_ACTIONS = new Map([
  ["send", "followUp"],
  ["steer", "steer"],
])

const BOOLEAN_OPTIONS = new Set(["json", "help", "version"])
const TRUE_VALUES = new Set(["1", "t", "T", "TRUE", "true", "True"])
const FALSE_VALUES = new Set(["0", "f", "F", "FALSE", "false", "False"])

function normalizeBooleanArguments(args) {
  const normalizedArgs = []
  const assignedValues = new Map()
  let optionsEnabled = true
  const tokens = args.trim() ? args.trim().split(/\s+/) : []

  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index]
    if (optionsEnabled && token === "--") {
      optionsEnabled = false
      normalizedArgs.push(token)
      continue
    }
    if (!optionsEnabled) {
      normalizedArgs.push(token)
      continue
    }
    if (["--instance", "--profile", "--from"].includes(token)) {
      normalizedArgs.push(token)
      if (tokens[index + 1] !== undefined && !tokens[index + 1].startsWith("--")) {
        normalizedArgs.push(tokens[index + 1])
        index += 1
      }
      continue
    }

    const match = token.match(/^--([a-z-]+)(?:=(.*))?$/)
    const shortHelp = token.match(/^-h(?:=(.*))?$/)
    const name = shortHelp ? "help" : match?.[1]
    if (!name || !BOOLEAN_OPTIONS.has(name)) {
      normalizedArgs.push(token)
      continue
    }

    const assigned = shortHelp ? shortHelp[1] : match[2]
    let value = true
    if (assigned !== undefined) {
      if (TRUE_VALUES.has(assigned)) {
        value = true
      } else if (FALSE_VALUES.has(assigned)) {
        value = false
      } else {
        throw new Error(`Invalid boolean value for --${name}: ${assigned}`)
      }
    }
    normalizedArgs.push(name === "help" && shortHelp ? "-h" : `--${name}`)
    assignedValues.set(name, value)
  }

  return { args: normalizedArgs, assignedValues }
}

export function parseOmpiArguments(args) {
  if (/^\s*(?:send|steer)(?:\s|$)/.test(args)) return parseSendArguments(args)

  const pairing = parsePairingArguments(args)
  if (pairing) return pairing

  if (/^\s*resume(?:\s|$)/.test(args)) {
    const [, argument, ...extra] = args.trim().split(/\s+/)
    if (extra.length === 0 && ["--help", "-h"].includes(argument)) {
      return {
        action: "help",
        helpTarget: "resume",
      }
    }
    const target = normalizePRResumeURL(argument)
    if (!target || extra.length !== 0) {
      throw new Error(RESUME_HELP[0])
    }
    return {
      action: "resume",
      target,
    }
  }

  const normalized = normalizeBooleanArguments(args)
  const parsed = parseArgs({
    args: normalized.args,
    options: {
      instance: { type: "string" },
      from: { type: "string" },
      profile: { type: "string" },
      json: { type: "boolean" },
      help: { type: "boolean", short: "h" },
      version: { type: "boolean" },
    },
    allowPositionals: true,
    tokens: true,
  })
  for (const [name, value] of normalized.assignedValues) {
    parsed.values[name] = value
  }
  const present = new Set(
    parsed.tokens.filter((token) => token.kind === "option").map((token) => token.name)
  )
  const positionals = [...parsed.positionals]

  if (parsed.values.help && parsed.values.version) {
    throw new Error("Choose either help or version.")
  }
  if (positionals.length === 0) {
    if (parsed.values.help) return { action: "help", values: parsed.values, present }
    if (parsed.values.version) return { action: "version", values: parsed.values, present }
    if (present.size === 0) return { action: "help", values: parsed.values, present }
    throw new Error(`Usage: /${COMMAND} COMMAND; use /${COMMAND} help.`)
  }

  const positionTokens = parsed.tokens.filter((token) => token.kind === "positional")
  const rootToken = positionTokens[0]
  if (positionals[0] === "help") {
    if (
      positionals.length > 2 ||
      [...present].some((name) => !["help", "version"].includes(name)) ||
      (positionals.length === 2 && !ACTION_COMPLETIONS.includes(positionals[1]))
    ) {
      throw new Error(`Usage: /ompi help [${ACTION_COMPLETIONS.join("|")}]`)
    }
    return {
      action: "help",
      helpTarget: positionals[1],
      values: parsed.values,
      present,
    }
  }
  if (positionals[0] === "version") {
    if (positionals.length !== 1 || present.size !== 0) {
      throw new Error("Usage: /ompi version")
    }
    return { action: "version", values: parsed.values, present }
  }

  if (positionals[0] === "restore") {
    if (
      parsed.tokens.some(
        (token) =>
          token.kind === "option" &&
          token.index < rootToken.index &&
          token.name !== "help" &&
          token.name !== "version"
      )
    ) {
      throw new Error("Usage: /ompi restore [NAME|COMMAND] [options]")
    }
    if (parsed.values.help) {
      return { action: "help", helpTarget: "restore", values: parsed.values, present }
    }
    if (parsed.values.version) {
      return { action: "version", values: parsed.values, present }
    }

    const [word, ...arguments_] = positionals.slice(1)
    if (word === RETIRED_RESTORE_IMPORT) {
      throw new Error(
        "Legacy import has been removed. Use restore history, list, or export for existing checkpoints."
      )
    }

    const operation = RESTORE_OPERATIONS.includes(word) ? word : word ? "named" : "menu"
    const allowed = new Set(["profile", "help", "version"])
    if (operation === "save") allowed.add("instance")
    if (["list", "history"].includes(operation)) allowed.add("json")
    if (["list", "export"].includes(operation)) allowed.add("from")
    if ([...present].some((option) => !allowed.has(option))) {
      throw new Error(`Invalid options for /ompi restore ${word ?? ""}.`)
    }
    if (present.has("from") && !/^[a-f0-9]{32}$/.test(parsed.values.from ?? "")) {
      throw new Error("--from requires a full 32-character checkpoint ID.")
    }
    const requiresArgument = ["save", "name", "slot", "from"].includes(operation)
    const maximumArguments = requiresArgument ? 1 : 0
    if (arguments_.length > maximumArguments || (requiresArgument && arguments_.length !== 1)) {
      throw new Error(`Invalid arguments for /ompi restore ${word ?? ""}.`)
    }
    if (["save", "name", "named"].includes(operation)) {
      const name = operation === "named" ? word : arguments_[0]
      validateRestoreName(name)
      if (present.has("instance") && !/^[a-f0-9]{32}$/.test(parsed.values.instance ?? "")) {
        throw new Error("--instance must be a full 32-character lowercase instance ID.")
      }
      return {
        action: "restore",
        operation,
        name,
        values: parsed.values,
        present,
      }
    }
    if (operation === "slot" || operation === "from") {
      if (!/^[a-f0-9]{32}$/.test(arguments_[0])) {
        throw new Error(`${operation} requires a full 32-character lowercase ID.`)
      }
      parsed.values[operation] = arguments_[0]
    }
    return {
      action: "restore",
      operation: operation === "menu" ? "menu" : `recovery-${operation}`,
      values: parsed.values,
      present,
    }
  }
  if (positionals[0] === "take-over") {
    if (
      positionals.length !== 1 ||
      [...present].some((name) => !["help", "version"].includes(name))
    ) {
      throw new Error("Usage: /ompi take-over")
    }
    if (parsed.values.help) {
      return { action: "help", helpTarget: "take-over", values: parsed.values, present }
    }
    if (parsed.values.version) {
      return { action: "version", values: parsed.values, present }
    }
    return { action: "take-over", values: parsed.values, present }
  }

  if (positionals[0] === "restart") {
    const [, first, second] = positionals
    const target = first === "now" ? undefined : first
    const isEmergency = first === "now" || second === "now"
    if (
      positionals.length > 3 ||
      (second !== undefined && (first === "now" || second !== "now")) ||
      [...present].some((option) => !["profile", "json", "help", "version"].includes(option))
    ) {
      throw new Error("Usage: /ompi restart [ID|all] [now] [--profile NAME] [--json]")
    }
    if (parsed.values.help) {
      return { action: "help", helpTarget: "restart", values: parsed.values, present }
    }
    if (parsed.values.version) {
      return { action: "version", values: parsed.values, present }
    }
    if (!target) {
      if (["profile", "json"].some((option) => present.has(option))) {
        throw new Error("Peer restart options require an ID or all target.")
      }
      return {
        action: "restart-wrapper",
        isEmergency,
        values: parsed.values,
      }
    }
    if (!RESTART_TARGET.test(target)) {
      throw new Error(
        "Restart target must be 'all' or a 1-32 character lowercase hexadecimal instance ID prefix."
      )
    }
    return {
      action: "restart",
      target,
      isEmergency,
      values: parsed.values,
    }
  }

  const action = positionals[0]
  if (!["list", "cleanup"].includes(action) || positionals.length !== 1) {
    throw new Error(`Usage: /${COMMAND} COMMAND; use /${COMMAND} help.`)
  }
  if (
    parsed.tokens.some(
      (token) =>
        token.kind === "option" &&
        token.index < rootToken.index &&
        token.name !== "help" &&
        token.name !== "version"
    )
  ) {
    throw new Error(`Usage: /${COMMAND} list|cleanup [options]`)
  }
  if ([...present].some((name) => !["profile", "json", "help", "version"].includes(name))) {
    throw new Error(`Usage: /ompi ${action} [--profile NAME] [--json]`)
  }
  if (parsed.values.help) {
    return { action: "help", helpTarget: action, values: parsed.values, present }
  }
  if (parsed.values.version) {
    return { action: "version", values: parsed.values, present }
  }
  return { action, values: parsed.values, present }
}

function parsePairingArguments(args) {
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

  const options = { help: { type: "boolean", short: "h" } }
  if (operation !== "identity") {
    options.profile = { type: "string" }
  }

  const { values, positionals } = parseArgs({ args: tokens, options, allowPositionals: true })
  if (values.help) return { action: "help", helpTarget: operation }

  const needsOperand = operation === "join" || operation === "revoke"
  if (positionals.length !== Number(needsOperand) || (needsOperand && !positionals[0])) {
    throw new Error(PAIRING_HELP[operation][0])
  }
  return { action: "pair", operation, target: positionals[0], values }
}

function parseSendArguments(args) {
  const tokens = args.matchAll(/\S+/g)
  const verb = tokens.next().value?.[0]
  const delivery = SEND_ACTIONS.get(verb)
  const values = {
    profile: undefined,
    json: false,
    delivery,
  }

  for (const token of tokens) {
    const word = token[0]
    if (word === "--json") {
      values.json = true
    } else if (word === "--profile") {
      const profile = tokens.next().value?.[0]
      if (!profile || profile.startsWith("-")) throw new Error("--profile requires a value.")
      values.profile = profile
    } else if (word.startsWith("--profile=")) {
      values.profile = word.slice("--profile=".length)
    } else if (word.startsWith("-")) {
      throw new Error(`Invalid options for /ompi ${verb}; use /ompi help ${verb}.`)
    } else {
      const message = args.slice(token.index + word.length + 1)
      if (!/^[a-f0-9]{1,32}$/.test(word) || !message.trim()) {
        const verbName = verb === "send" ? "Send" : "Steer"
        throw new Error(`${verbName} requires one ID prefix followed by a nonempty message.`)
      }
      if (Buffer.byteLength(message, "utf8") > 16 * 1024) {
        throw new Error("Message exceeds 16 KiB.")
      }
      return { action: "send", target: word, message, values }
    }
  }
  throw new Error(`Usage: /ompi ${verb} [--profile NAME] [--json] ID MESSAGE`)
}
