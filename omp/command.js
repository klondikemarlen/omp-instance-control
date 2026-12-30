import packageJson from "../package.json" with { type: "json" }
import { getScope } from "../protocol/index.js"
import { createTransport } from "../linux/transport.js"
import {
  formatListRows,
  formatRows,
  listInstances,
  restartInstances,
  sendMessage,
} from "../cli/client.js"
import { waitForRestarts } from "../cli/restart-wait.js"
import { listProfileNames } from "../linux/profiles.js"
import { listSavedSessions } from "../linux/restore.js"
import { prepareTakeover } from "./take-over.js"
import { listRecoveryCheckpoints, listRecoverySlotIds } from "../linux/recovery.js"
import { recordSlashUsage } from "../linux/usage.js"
import {
  hasControlGroup,
  PAIRING_HELP,
  readGroupCompletions,
  runGroupLive,
  runGroupPairing,
} from "./group.js"
import {
  ACTION_COMPLETIONS,
  COMMAND,
  parseOmpiArguments,
  RESTART_TARGET,
  RESTORE_OPERATIONS,
  RETIRED_RESTORE_IMPORT,
  SEND_ACTIONS,
} from "./command-arguments.js"
import { createRestoreCommand, getRestoreScope } from "./recovery-command.js"
import { resumePullRequest, RESUME_HELP } from "./pr-resume.js"
import { observationSignal, requestWrapperRestart, selfRestartMessage } from "./restart.js"

const PROGRESS_WIDGET = "ompi-restart-progress"
const ROOT_COMPLETIONS = ["help", "version", ...ACTION_COMPLETIONS]
const EVERYDAY_ROOT_COMPLETIONS = ROOT_COMPLETIONS.filter(
  (value) => value !== "cleanup" && value !== "take-over"
)
const LIST_COMPLETIONS = ["--profile", "--json"]
const RESTORE_LIST_COMPLETIONS = ["--json", "--from", "--profile"]
const RESTORE_SAVE_COMPLETIONS = ["--instance", "--profile"]
const RESTORE_HISTORY_COMPLETIONS = ["--json", "--profile"]
const GROUP_COMPLETION_MAX_AGE = 2_000

const SEND_COMPLETIONS = ["--profile", "--json"]

function isMainTerminal(ctx) {
  return ctx.agent.kind === "main" && ctx.mode === "tui"
}

function normalizeProfile(profile) {
  return profile === "" ? undefined : profile
}

function completionItem(value, label = value) {
  return { value, label }
}

function completionValues(items, completedTokens, tokenPrefix) {
  const argumentPrefix = completedTokens.length > 0 ? `${completedTokens.join(" ")} ` : ""
  return items
    .filter((item) => item.value.startsWith(tokenPrefix))
    .map((item) => completionItem(`${argumentPrefix}${item.value}`, item.label))
}

function selectedProfile(tokens) {
  let profile
  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index]
    if (token.startsWith("--profile=")) {
      profile = token.slice("--profile=".length)
    } else if (token === "--profile" && tokens[index + 1] && !tokens[index + 1].startsWith("-")) {
      profile = tokens[index + 1]
    }
  }
  return normalizeProfile(profile)
}

function controlScope(cwd, profile, managedScope) {
  if (managedScope && (!profile || profile === managedScope.profile)) return managedScope

  return getScope({ cwd, profile })
}

function scopeRestoreInstanceIds(completionIds, tokens, defaultScope) {
  try {
    const scope = getRestoreScope(selectedProfile(tokens), defaultScope)
    return completionIds.get(scope.id) ?? new Set()
  } catch {
    return new Set()
  }
}

function scopeSavedNames(completionNames, tokens, defaultScope) {
  try {
    const scope = getRestoreScope(selectedProfile(tokens), defaultScope)
    return completionNames.get(scope.id) ?? []
  } catch {
    return []
  }
}

function scopeRecoveryIds(recoveryIds, tokens, defaultScope) {
  try {
    const scope = getRestoreScope(selectedProfile(tokens), defaultScope)
    return recoveryIds.get(scope.id) ?? { checkpoints: [], slots: [] }
  } catch {
    return { checkpoints: [], slots: [] }
  }
}

function completionContext(tokens) {
  const valueOptions = new Set(["profile", "instance", "from"])
  const options = new Set()
  const positionals = []
  let pendingValue

  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index]
    if (token === "--") return { options, positionals, ended: true }
    if (!token.startsWith("-")) {
      positionals.push(token)
      continue
    }

    const name = token === "-h" ? "help" : token.slice(2).split("=")[0]
    options.add(name)
    if (!valueOptions.has(name) || token.includes("=")) continue

    const next = tokens[index + 1]
    if (next !== undefined && !next.startsWith("-")) {
      index += 1
    } else if (next === undefined) {
      pendingValue = name
    }
  }
  return { options, positionals, pendingValue, ended: false }
}

function getRestoreCompletions(
  completedTokens,
  tokenPrefix,
  context,
  completionIds,
  completionNames,
  defaultScope,
  recoveryIds
) {
  const { options, positionals, pendingValue } = context
  const [word] = positionals
  const operation = RESTORE_OPERATIONS.includes(word) ? word : word ? "named" : "menu"
  let candidates = ["--profile"]
  if (operation === "save") candidates = RESTORE_SAVE_COMPLETIONS
  if (operation === "list") candidates = RESTORE_LIST_COMPLETIONS
  if (operation === "history") candidates = RESTORE_HISTORY_COMPLETIONS
  if (operation === "export") candidates = ["--from", "--profile"]
  if ([...options].some((option) => !candidates.includes(`--${option}`))) return []
  const needsArgument = ["save", "name", "slot", "from"].includes(operation)
  const maximumWords = needsArgument ? 2 : 1
  if (positionals.length > maximumWords) return []

  if (pendingValue === "instance" || tokenPrefix.startsWith("--instance=")) {
    if (operation !== "save" || positionals.length !== 2) return []
    const prefix = tokenPrefix.startsWith("--instance=") ? "--instance=" : ""
    return completionValues(
      [...scopeRestoreInstanceIds(completionIds, completedTokens, defaultScope)].map((id) =>
        completionItem(`${prefix}${id}`)
      ),
      completedTokens,
      tokenPrefix
    )
  }
  if (pendingValue === "from" || tokenPrefix.startsWith("--from=")) {
    if (!["list", "export"].includes(operation)) return []
    const inline = tokenPrefix.startsWith("--from=") ? "--from=" : ""
    return completionValues(
      scopeRecoveryIds(recoveryIds, completedTokens, defaultScope).checkpoints.map((id) =>
        completionItem(`${inline}${id}`)
      ),
      completedTokens,
      tokenPrefix
    )
  }
  if (pendingValue) return []
  if (needsArgument && positionals.length === 1) {
    if (operation === "slot" || operation === "from") {
      const ids = scopeRecoveryIds(recoveryIds, completedTokens, defaultScope)
      return completionValues(
        (operation === "slot" ? ids.slots : ids.checkpoints).map((id) => completionItem(id)),
        completedTokens,
        tokenPrefix
      )
    }
    if (operation !== "name") return []
  } else if (tokenPrefix.startsWith("-")) {
    return completionValues(
      candidates
        .filter((option) => !options.has(option.slice(2)))
        .map((value) => completionItem(value)),
      completedTokens,
      tokenPrefix
    )
  } else if (operation !== "menu") {
    return []
  }
  const names = scopeSavedNames(completionNames, completedTokens, defaultScope).map(
    ({ name, unavailable }) =>
      completionItem(
        operation === "menu" &&
          (RESTORE_OPERATIONS.includes(name) || name === RETIRED_RESTORE_IMPORT)
          ? `name ${name}`
          : name,
        unavailable ? `${name} (unavailable: ${safeTerminalText(unavailable)})` : name
      )
  )
  return completionValues(
    operation === "menu"
      ? [...RESTORE_OPERATIONS.map((value) => completionItem(value)), ...names]
      : names,
    completedTokens,
    tokenPrefix
  )
}

function getArgumentCompletions(
  argumentText,
  completionIds,
  completionNames,
  profileNames,
  defaultScope,
  recoveryIds,
  { liveTargets, groupCompletions }
) {
  const trailingSpace = /\s$/.test(argumentText)
  const tokens = argumentText.trim() ? argumentText.trim().split(/\s+/) : []
  const tokenPrefix = trailingSpace ? "" : (tokens.pop() ?? "")
  const completedTokens = trailingSpace ? tokens : [...tokens]
  if (SEND_ACTIONS.has(completedTokens[0])) {
    return getSendCompletions(completedTokens, tokenPrefix, liveTargets, profileNames)
  }
  const context = completionContext(completedTokens.slice(1))
  if (context.ended || context.options.has("help") || context.options.has("version")) return []

  if (completedTokens.length === 0) {
    const candidates = tokenPrefix ? ROOT_COMPLETIONS : EVERYDAY_ROOT_COMPLETIONS
    return completionValues(
      candidates.map((value) => completionItem(value)),
      completedTokens,
      tokenPrefix
    )
  }
  const command = completedTokens[0]
  if (command === "help") {
    if (completedTokens.length > 1) return []
    return completionValues(
      ACTION_COMPLETIONS.map((value) => completionItem(value)),
      completedTokens,
      tokenPrefix
    )
  }
  if (command === "resume") {
    if (completedTokens.length === 1 && tokenPrefix.startsWith("-")) {
      return completionValues([completionItem("--help")], completedTokens, tokenPrefix)
    }
    return []
  }
  const isPairing = Object.hasOwn(PAIRING_HELP, command)
  if (!isPairing && !["restore", "restart", "list", "cleanup"].includes(command)) return []
  if (command === "restore" && context.positionals[0] === RETIRED_RESTORE_IMPORT) return []

  if (context.pendingValue === "profile" || tokenPrefix.startsWith("--profile=")) {
    const inline = tokenPrefix.startsWith("--profile=")
    return completionValues(
      profileNames.map((name) => completionItem(inline ? `--profile=${name}` : name, name)),
      completedTokens,
      tokenPrefix
    )
  }
  if (command === "restore") {
    return getRestoreCompletions(
      completedTokens,
      tokenPrefix,
      context,
      completionIds,
      completionNames,
      defaultScope,
      recoveryIds
    )
  }
  if (context.pendingValue) return []

  if (isPairing) {
    if ([...context.options].some((option) => option !== "profile")) return []

    if (tokenPrefix.startsWith("-")) {
      const candidates = context.options.has("profile") ? ["--help"] : ["--profile", "--help"]
      return completionValues(
        candidates.map((value) => completionItem(value)),
        completedTokens,
        tokenPrefix
      )
    }
    if (context.positionals.length !== 0 || !["join", "revoke"].includes(command)) return []

    const suggestions = groupCompletions(completedTokens)
    const words = command === "join" ? suggestions?.pending : suggestions?.members
    return completionValues(
      (words ?? []).map((word) => completionItem(word)),
      completedTokens,
      tokenPrefix
    )
  }

  if (command === "restart") {
    const [target, modifier] = context.positionals
    if (
      context.positionals.length > 2 ||
      (target !== undefined && target !== "now" && !RESTART_TARGET.test(target)) ||
      (modifier !== undefined && (target === "now" || modifier !== "now")) ||
      [...context.options].some((option) => option !== "profile" && option !== "json")
    ) {
      return []
    }
    if (!tokenPrefix.startsWith("-")) {
      let candidates = []
      if (target === undefined) {
        const ids = liveTargets(completedTokens)
        candidates = ["all", ...ids]
        if (context.options.size === 0) candidates.unshift("now")
      } else if (target !== "now" && modifier === undefined) {
        candidates = ["now"]
      }
      return completionValues(
        candidates.map((value) => completionItem(value)),
        completedTokens,
        tokenPrefix
      )
    }
  } else if (context.positionals.length > 0) {
    return []
  }
  if (!tokenPrefix.startsWith("-")) return []
  if (command === "restart" && context.positionals[0] === "now") return []

  return completionValues(
    LIST_COMPLETIONS.filter((option) => !context.options.has(option.slice(2))).map((value) =>
      completionItem(value)
    ),
    completedTokens,
    tokenPrefix
  )
}

function getSendCompletions(completedTokens, tokenPrefix, liveTargets, profileNames) {
  const options = new Set()
  let pendingProfile = false
  for (const token of completedTokens.slice(1)) {
    if (pendingProfile) {
      pendingProfile = false
    } else if (token === "--profile") {
      options.add("--profile")
      pendingProfile = true
    } else if (token.startsWith("--profile=")) {
      options.add("--profile")
    } else if (SEND_COMPLETIONS.includes(token)) {
      options.add(token)
    } else {
      return []
    }
  }
  if (pendingProfile || tokenPrefix.startsWith("--profile=")) {
    const inline = tokenPrefix.startsWith("--profile=")
    return completionValues(
      profileNames.map((name) => completionItem(inline ? `--profile=${name}` : name, name)),
      completedTokens,
      tokenPrefix
    )
  }
  const candidates = tokenPrefix.startsWith("-")
    ? SEND_COMPLETIONS.filter((option) => !options.has(option))
    : [...liveTargets(completedTokens)]
  return completionValues(
    candidates.map((value) => completionItem(value)),
    completedTokens,
    tokenPrefix
  )
}

function replaceCompletionIds(scope, records, completionIds) {
  completionIds.set(scope.id, new Set(records.map((record) => record.instanceId)))
}

function rowsFromProgress(rows, watchedRows) {
  const watchedById = new Map(watchedRows.map((row) => [row.instanceId, row]))
  return rows.map((row) => watchedById.get(row.instanceId) ?? row)
}

function outcomeSummary(rows) {
  const counts = new Map()
  for (const row of rows) {
    const label = row.status === "online" ? "reachable" : row.status
    counts.set(label, (counts.get(label) ?? 0) + 1)
  }

  if (rows.length === 0) {
    return "No participating instances in this scope."
  }

  return [...counts].map(([label, count]) => `${count} ${label}`).join(", ")
}

function notifyRows(ctx, rows, json, format = formatRows) {
  const hasFailure = rows.some((row) =>
    ["blocked", "failed", "unknown", "unreachable", "restarting", "waiting"].includes(row.status)
  )
  if (json) {
    ctx.ui.notify(JSON.stringify(rows), hasFailure ? "warning" : "info")
    return
  }

  const lines = [outcomeSummary(rows), format(rows)]
  if (format !== formatGroupRows && rows.some((row) => row.status === "unreachable")) {
    lines.push("Unreachable registrations may be stale. Run /ompi cleanup for safe cleanup.")
  }

  ctx.ui.notify(lines.filter(Boolean).join("\n"), hasFailure ? "warning" : "info")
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
      return [member, detail, row.batch && safeTerminalText(row.batch)].filter(Boolean).join("  ")
    })
    .join("\n")
}

function safeTerminalText(value) {
  return String(value).replace(
    // eslint-disable-next-line no-control-regex -- Escape untrusted terminal control bytes.
    /[\u0000-\u001f\u007f-\u009f]/g,
    (character) => `\\u${character.charCodeAt(0).toString(16).padStart(4, "0")}`
  )
}

function cleanupSummary(results) {
  if (results.length === 0) {
    return "No stale instance records or sockets found."
  }

  const counts = new Map()
  for (const result of results) {
    counts.set(result.status, (counts.get(result.status) ?? 0) + 1)
  }
  return `Cleanup: ${counts.get("removed") ?? 0} removed, ${counts.get("preserved") ?? 0} retained, ${counts.get("failed") ?? 0} failed.`
}

function notifyCleanup(ctx, results, json) {
  const hasFailure = results.some((result) => result.status === "failed")
  if (json) {
    ctx.ui.notify(JSON.stringify(results), hasFailure ? "warning" : "info")
    return
  }

  const lines = [cleanupSummary(results)]
  for (const result of results) {
    if (result.status === "preserved") continue

    const line = `${result.instanceId.slice(0, 12)} ${result.status}: ${result.reason}`
    lines.push(safeTerminalText(line))
  }
  if (results.some((result) => result.status === "preserved")) {
    lines.push(
      "Retained registrations have live or uncertain owners; --json shows safety reasons. Cleanup does not stop terminals or cancel restarts."
    )
  }
  ctx.ui.notify(lines.join("\n"), hasFailure ? "warning" : "info")
}

function renderPeerProgress(ctx, rows, started, frame) {
  const spinner = ["|", "/", "-", "\\"][frame % 4]
  const elapsed = Math.floor((Date.now() - started) / 1000)
  const lines = [`Peer restarts: ${outcomeSummary(rows)} (${elapsed}s)`]
  for (const row of rows) {
    const pending = row.status === "waiting" || row.status === "restarting"
    let marker = "!"
    let color = "error"
    if (pending) {
      marker = spinner
      color = "accent"
    } else if (row.status === "restarted") {
      marker = "+"
      color = "success"
    } else if (row.status === "exited") {
      marker = "·"
      color = "dim"
    }

    const line = `${marker} ${formatRows([row])}`
    lines.push(process.env.NO_COLOR === undefined ? ctx.ui.theme.fg(color, line) : line)
  }

  lines.push("OMP owns settlement. Ctrl-C stops watching, not accepted restarts.")
  if (rows.some((row) => row.status === "waiting")) {
    lines.push(
      "Waiting: a first saved response, active turns, queued work or jobs may defer restart."
    )
  }
  if (rows.some((row) => row.status === "unreachable")) {
    lines.push("Possibly stale: run /ompi cleanup (safe, explicit cleanup).")
  }
  ctx.ui.setWidget(PROGRESS_WIDGET, lines, { placement: "aboveEditor" })
}

export function registerOmpiCommand(
  pi,
  {
    getRuntime = () => undefined,
    runPRResume = (url, ctx) => resumePullRequest(url, ctx, getRuntime, pi),
  } = {}
) {
  const keybindings = pi.pi.KeybindingsManager.inMemory({ "app.clear": "ctrl+c" })
  const completionIds = new Map()
  const groupSuggestions = new Map()
  const completionNames = new Map()
  const recoveryIds = new Map()
  let completionCwd
  let profileNames = ["default"]

  function refreshGroupCompletions(scope, cwd, { force = false } = {}) {
    if (!hasControlGroup(scope)) {
      groupSuggestions.delete(scope.id)
      return
    }

    let cache = groupSuggestions.get(scope.id)
    if (!cache) {
      cache = { checkedAt: 0 }
      groupSuggestions.set(scope.id, cache)
    }
    if (cache.inProgress) {
      return force
        ? cache.inProgress.then(() => refreshGroupCompletions(scope, cwd, { force }))
        : cache.inProgress
    }
    if (!force && Date.now() - cache.checkedAt < GROUP_COMPLETION_MAX_AGE) return

    cache.inProgress = readGroupCompletions(scope, cwd, getRuntime()?.launch)
      .then(
        (values) => {
          cache.values = values
        },
        () => {
          cache.values = undefined
        }
      )
      .finally(() => {
        cache.checkedAt = Date.now()
        cache.inProgress = undefined
      })
    return cache.inProgress
  }

  function completionScope(tokens) {
    return controlScope(completionCwd, selectedProfile(tokens), getRuntime()?.launch.scope)
  }

  function groupCompletions(tokens) {
    if (!completionCwd) return undefined

    try {
      const scope = completionScope(tokens)
      refreshGroupCompletions(scope, completionCwd)
      return groupSuggestions.get(scope.id)?.values
    } catch {
      return undefined
    }
  }

  function liveTargets(tokens) {
    try {
      const scope = completionScope(tokens)
      const group = groupCompletions(tokens)
      if (group?.linked) return group.targets

      return completionIds.get(scope.id) ?? []
    } catch {
      return []
    }
  }

  async function refreshProfileNames(scope) {
    try {
      profileNames = await listProfileNames(scope)
    } catch {
      profileNames = [...new Set(["default", scope.profile])]
    }
    return profileNames
  }

  async function refreshSavedNameCompletions(profiles) {
    const managedScope = getRuntime()?.launch.scope
    for (const profile of profiles) {
      let selectedScope
      try {
        selectedScope = getRestoreScope(profile, managedScope)
        const saved = await listSavedSessions(selectedScope)
        const checkpoints = await listRecoveryCheckpoints(selectedScope)
        completionNames.set(selectedScope.id, saved)
        const slots = await listRecoverySlotIds(selectedScope)
        recoveryIds.set(selectedScope.id, {
          checkpoints: checkpoints.map((checkpoint) => checkpoint.checkpointId),
          slots,
        })
      } catch {
        if (selectedScope) {
          completionNames.set(selectedScope.id, [])
          recoveryIds.set(selectedScope.id, { checkpoints: [], slots: [] })
        }
      }
    }
  }

  async function refreshCompletionIds(ctx, profile) {
    completionCwd = ctx.cwd
    let scope
    let restoreScope
    try {
      const managedScope = getRuntime()?.launch.scope
      scope = controlScope(ctx.cwd, normalizeProfile(profile), managedScope)
      restoreScope = getRestoreScope(profile, getRuntime()?.launch.scope)
      const profiles = await refreshProfileNames(scope)
      const scopes = new Map([
        [scope.id, scope],
        [restoreScope.id, restoreScope],
      ])
      for (const profile of profiles) {
        const selectedScope = controlScope(ctx.cwd, profile, managedScope)
        scopes.set(selectedScope.id, selectedScope)
      }
      const refreshDiscovery = [...scopes.values()].map(async (selectedScope) => {
        try {
          const transport = await createTransport(selectedScope)
          const records = await transport.readRecords()
          replaceCompletionIds(selectedScope, records, completionIds)
        } catch {
          completionIds.delete(selectedScope.id)
        }
      })
      await Promise.all([
        ...refreshDiscovery,
        refreshGroupCompletions(scope, ctx.cwd),
        refreshSavedNameCompletions(profiles),
      ])
    } catch {
      if (scope) {
        completionIds.set(scope.id, new Set())
      }
      if (restoreScope) {
        completionIds.set(restoreScope.id, new Set())
      }
    }
  }

  const restoreCommand = createRestoreCommand(pi, { getRuntime, refreshCompletionIds })

  pi.registerCommand(COMMAND, {
    description:
      "Control and pair OMP terminals, resume PR conversations, recover sessions, or prepare takeover",
    getArgumentCompletions(argumentText) {
      return getArgumentCompletions(
        argumentText,
        completionIds,
        completionNames,
        profileNames,
        getRuntime()?.launch.scope,
        recoveryIds,
        { liveTargets, groupCompletions }
      )
    },
    async handler(args, ctx) {
      if (!isMainTerminal(ctx)) {
        ctx.ui.notify("Instance control requires a main OMP terminal.", "error")
        return
      }
      completionCwd = ctx.cwd

      try {
        const { action, operation, name, helpTarget, target, message, isEmergency, values } =
          parseOmpiArguments(args)
        if (action === "help") {
          const help = {
            root: [
              "Usage: /ompi COMMAND",
              "list                 Show private-group members and participating terminals",
              "identity             Show this profile's identity or save a connection card",
              "join WORDS|PATH      Request or approve a private-group connection",
              "leave                Withdraw this profile from its private group",
              "revoke WORDS         Withdraw another member as group administrator",
              "restart [ID|all] [now]  Restart this terminal, one peer, or all in scope",
              "send ID MESSAGE      Queue a follow-up message for a peer",
              "steer ID MESSAGE     Redirect a peer's active work with a message",
              "restore [NAME]       Choose a recoverable conversation",
              "resume PR_URL        Switch to the original saved PR conversation",
              "cleanup              Remove safely confirmed stale registrations",
              "take-over            Prepare a plain-OMP session for manual relaunch",
              "help [COMMAND]       Show usage and advanced options",
              "version              Show the controller version",
            ],
            ...PAIRING_HELP,
            list: ["Usage: /ompi list [--profile NAME] [--json]"],
            send: [
              "Usage: /ompi send [--profile NAME] [--json] ID MESSAGE",
              "ID may be a unique 1-32 character lowercase hexadecimal instance-ID prefix.",
              "Options precede ID. Everything after ID is literal text, not shell syntax.",
              "Send queues a follow-up behind current work; idle delivery starts a turn.",
              "Submitted means handed to OMP's message API, not processed or completed.",
            ],
            steer: [
              "Usage: /ompi steer [--profile NAME] [--json] ID MESSAGE",
              "ID may be a unique 1-32 character lowercase hexadecimal instance-ID prefix.",
              "Options precede ID. Everything after ID is literal text, not shell syntax.",
              "Steer redirects active work; idle delivery starts a turn.",
              "Submitted means handed to OMP's message API, not processed or completed.",
            ],
            restart: [
              "Usage: /ompi restart [ID|all] [now] [--profile NAME] [--json]",
              "ID may be a unique 1-32 character lowercase hexadecimal instance-ID prefix.",
              "With no target, select only this terminal.",
              "Without now, OMP settles active and queued work without sending a message, then replaces the native wrapper and OMP. Explicit exit suppresses relaunch.",
              "With now, the same wrapper interrupts and reloads OMP and its plugins, then continues the unfinished request. Unsaved work may be lost.",
              "Ctrl-C in a restart progress view stops observation only.",
            ],
            cleanup: ["Usage: /ompi cleanup [--profile NAME] [--json]"],
            resume: RESUME_HELP,
            restore: [
              "Usage: /ompi restore [NAME] [--profile NAME]",
              "/ompi restore save NAME [--instance ID] [--profile NAME]",
              "/ompi restore name NAME",
              "/ompi restore list [--json] [--from CHECKPOINT]",
              "/ompi restore history [--json]",
              "/ompi restore checkpoint",
              "/ompi restore slot ID",
              "/ompi restore from CHECKPOINT",
              "/ompi restore export [--from CHECKPOINT]",
              "All recovery operations accept --profile NAME.",
              "Selection prepares a command to copy before graceful exit; paste it at the shell.",
            ],
            "take-over": [
              "/ompi take-over prepares the current saved session for manual relaunch under ompi.",
            ],
          }
          const lines = helpTarget ? help[helpTarget] : help.root
          ctx.ui.notify(lines.join("\n"), "info")
          return
        }
        if (action === "version") {
          ctx.ui.notify(`omp-instance-control ${packageJson.version}`, "info")
          return
        }

        let feature = action
        if (action === "pair") {
          feature = operation
        } else if (action === "restore") {
          if (operation === "named" || operation === "menu") {
            feature = "restore.select"
          } else {
            feature = `restore.${operation.replace(/^recovery-/, "")}`
          }
        } else if (action === "restart-wrapper") {
          feature = "restart"
        } else if (action === "send" && values.delivery === "steer") {
          feature = "steer"
        } else if (action === "resume") {
          // Preserve the stored counter after moving resume out of work.
          feature = "work.resume"
        }
        await recordSlashUsage(feature, getRuntime()?.launch?.scope)

        if (action === "resume") {
          const { message } = await runPRResume(target, ctx)
          ctx.ui.notify(message, "info")
          return
        }

        if (action === "restore") {
          await restoreCommand(ctx, { operation, name, values })
          return
        }
        if (action === "take-over") {
          if (getRuntime()) {
            throw new Error("This session already runs under ompi; use /ompi restart.")
          }
          const command = await prepareTakeover(ctx)
          const confirmed = await ctx.ui.confirm(
            "Take Over With ompi",
            `Copy this command now. After OMP exits, paste it in your shell:\n\n${command}\n\nExit gracefully? No replacement starts automatically.`
          )
          if (!confirmed) {
            return
          }

          if ((await prepareTakeover(ctx)) !== command) {
            throw new Error(
              "The session changed while the command was displayed; run /ompi take-over again."
            )
          }

          pi.appendEntry("ompi-take-over", { command })
          ctx.shutdown()
          return
        }

        if (action === "restart-wrapper") {
          await requestWrapperRestart(getRuntime(), {
            isEmergency,
          })
          ctx.ui.notify(selfRestartMessage(isEmergency), "info")
          return
        }

        const runtime = getRuntime()
        const launch = runtime?.launch
        const scope = controlScope(ctx.cwd, normalizeProfile(values.profile), launch?.scope)
        if (action === "pair") {
          await runGroupPairing(ctx, operation, target, scope, launch)
          await refreshGroupCompletions(scope, ctx.cwd, { force: true })
          return
        }

        if (action !== "cleanup" && hasControlGroup(scope)) {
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
          if (rows) notifyRows(ctx, rows, values.json === true, formatGroupRows)
          if (diagnostics) ctx.ui.notify(diagnostics, "warning")
          if (
            action === "list" ||
            rows?.some((row) => row.status === "restarted" || row.status === "exited")
          ) {
            await refreshGroupCompletions(scope, ctx.cwd, { force: true })
          }
          return
        }

        const transport = await createTransport(scope)
        if (action === "cleanup") {
          const results = await transport.cleanupRecords()
          notifyCleanup(ctx, results, values.json === true)
          return
        }

        if (action === "list") {
          const rows = await listInstances(transport)
          replaceCompletionIds(
            scope,
            rows.map((row) => row.record),
            completionIds
          )
          await refreshProfileNames(scope)
          notifyRows(ctx, rows, values.json === true, formatListRows)
          return
        }
        if (action === "send") {
          const rows = await sendMessage(transport, {
            instanceId: target,
            text: message,
            delivery: values.delivery,
          })
          if (values.json) {
            notifyRows(ctx, rows, true)
          } else {
            const [row] = rows
            if (row.status === "submitted") {
              ctx.ui.notify(
                safeTerminalText(
                  `${row.instanceId} submitted ${row.data.messageId} ${row.data.delivery}`
                ),
                "info"
              )
            } else {
              notifyRows(ctx, rows, false)
            }
          }
          return
        }

        const ownInstanceId = launch?.scope.id === scope.id ? runtime.instanceId : null
        const rows = await restartInstances(transport, {
          all: target === "all",
          instanceId: target === "all" ? undefined : target,
          isEmergency,
        })
        const selfRow = ownInstanceId && rows.find((row) => row.instanceId === ownInstanceId)
        let finalRows = rows
        let observationMessage

        if (selfRow && ["accepted", "unknown"].includes(selfRow.status)) {
          if (selfRow.status === "unknown") {
            observationMessage =
              "The restart acknowledgement is unknown; this terminal cannot observe its own relaunch."
          } else {
            observationMessage = selfRestartMessage(isEmergency)
          }
        } else {
          const acceptedRows = rows.filter((row) => row.status === "accepted")
          if (acceptedRows.length > 0) {
            const controller = new AbortController()
            const signal = observationSignal(controller.signal, isEmergency)
            let lastProgress = rows.map((row) => ({
              ...row,
              status: row.status === "accepted" ? "waiting" : row.status,
            }))
            const started = Date.now()
            let frame = 0
            const renderProgress = () => renderPeerProgress(ctx, lastProgress, started, frame++)
            const stopListening = ctx.ui.onTerminalInput((data) => {
              if (keybindings.matches(data, "app.clear")) {
                controller.abort(new Error("Restart observation cancelled."))
                return { consume: true }
              }
              return undefined
            })
            const animation = setInterval(renderProgress, 125)
            try {
              const watchedRows = await waitForRestarts(transport, acceptedRows, {
                signal,
                isEmergency,
                onProgress(progressRows) {
                  lastProgress = rowsFromProgress(
                    rows,
                    progressRows.map((row) => ({ ...row }))
                  )
                  renderProgress()
                },
              })
              finalRows = rowsFromProgress(rows, watchedRows)
              if (
                watchedRows.some((row) => row.status === "restarted" || row.status === "exited")
              ) {
                await refreshCompletionIds(ctx, values.profile)
              }
            } catch (error) {
              finalRows = rowsFromProgress(rows, lastProgress)
              if (controller.signal.aborted) {
                observationMessage =
                  "Restart observation cancelled; accepted restart requests remain active."
              } else if (signal.aborted) {
                observationMessage =
                  "Emergency restart observation timed out without confirming every replacement."
                for (const row of finalRows) {
                  if (row.status === "waiting" || row.status === "restarting") {
                    row.status = "unknown"
                    row.error =
                      "Emergency restart observation timed out before confirming this replacement."
                  }
                }
              } else {
                observationMessage = `Restart requests were accepted, but observation stopped: ${error.message}`
              }
            } finally {
              clearInterval(animation)
              stopListening()
              ctx.ui.setWidget(PROGRESS_WIDGET, undefined)
            }
          }
        }

        notifyRows(ctx, finalRows, values.json === true)
        if (isEmergency && !observationMessage && rows.some((row) => row.status === "accepted")) {
          observationMessage = "Emergency restart may lose unsaved work."
        }
        if (observationMessage) {
          ctx.ui.notify(observationMessage, "warning")
        }
      } catch (error) {
        ctx.ui.notify(safeTerminalText(error.message), "error")
      }
    },
  })

  return refreshCompletionIds
}
