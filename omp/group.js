import { execFile } from "node:child_process"
import { existsSync } from "node:fs"
import path from "node:path"

import { helperError, INSTALL_HELP, nativeInvocation, safePrompt } from "./group-native.js"

const WORDS = /^[a-z]+(?:-[a-z]+){4}$/
const INSTANCE_ID = /^[a-f0-9]{32}$/
const COMPLETION_TIMEOUT = 3_000
const START_TIMEOUT = 15_000
const MAX_OUTPUT = 8 * 1024 * 1024
const OBSERVATION_STOPPED =
  "Restart observation stopped. Accepted requests can still restart; check /ompi list for results."

export function hasControlGroup(scope) {
  // Missing membership state for an existing key must not turn a group restart into a local one.
  const directory = path.join(scope.agentDir, "ompi-control", scope.id)
  return (
    existsSync(path.join(directory, "state.json")) ||
    existsSync(path.join(directory, "identity.json"))
  )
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
      if (!interrupted) {
        interrupted = child.kill("SIGINT")
      }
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

  const linked = values.linked === true
  const validMemberFingerprints = matches(values.members, WORDS)
  const validTargetInstanceIds = matches(values.targets, INSTANCE_ID)
  return { linked, members: validMemberFingerprints, targets: validTargetInstanceIds }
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
