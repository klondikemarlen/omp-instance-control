import { createHash } from "node:crypto"
import { unlinkSync } from "node:fs"
import path from "node:path"

import {
  ensurePrivateDirectory,
  privateFileExists,
  writePrivateJson,
  writePrivateMarker,
} from "./restart-markers.js"

// Keep the marker and snapshot formats in sync with restart_diagnostics.go.
const OBSERVATION_MARKER = "restart-observation.json"
const ONLINE_MARKER = "restart-online.json"
const CANONICAL_UUID = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/

export function recordRestartShutdownRequested(launch, requestId, previousInstanceId) {
  const identity = restartIdentity(requestId, previousInstanceId)
  if (!identity) return

  recordObservation(launch.scope, identity, "shutdown-requested")
  writePrivateMarker(launch, OBSERVATION_MARKER, identity)
}

export function recordRestartShutdownRejected(launch, requestId, previousInstanceId) {
  const identity = restartIdentity(requestId, previousInstanceId)
  if (!identity) return

  recordObservation(launch.scope, identity, "shutdown-rejected", "shutdown-rejected")
}

export function recordRestartSuppressed(launch, requestId, previousInstanceId) {
  const identity = restartIdentity(requestId, previousInstanceId)
  if (!identity) return

  recordObservation(launch.scope, identity, "restart-suppressed")
  clearRestartObservation(launch)
}

export function clearRestartObservation(launch) {
  try {
    ensurePrivateDirectory(launch.directory, { create: false })
    unlinkSync(path.join(launch.directory, OBSERVATION_MARKER))
  } catch {
    // Missing or unavailable diagnostic state never changes the launch outcome.
  }
}

export function recordReplacementSessionMismatch(launch) {
  const { operationId, previousInstanceId } = launch.lastRestart
  const identity = restartIdentity(operationId, previousInstanceId)
  if (!identity) return

  recordObservation(launch.scope, identity, "replacement-failed", "replacement-session-mismatch")
}

export function recordReplacementOnline(launch) {
  if (!launch.lastRestart) return

  const { operationId, previousInstanceId } = launch.lastRestart
  const identity = restartIdentity(operationId, previousInstanceId)
  if (!identity) return

  try {
    ensurePrivateDirectory(launch.directory, { create: false })
    // The wrapper clears this marker for each child. An in-place OMP reload
    // is not a new replacement and must not overwrite a later bucket entry.
    if (privateFileExists(path.join(launch.directory, ONLINE_MARKER))) return
  } catch {
    // Still attempt the independently scoped snapshot.
  }

  recordObservation(launch.scope, identity, "replacement-online")
  writePrivateMarker(launch, ONLINE_MARKER, identity)
}

function restartIdentity(requestId, previousInstanceId) {
  if (
    typeof previousInstanceId !== "string" ||
    previousInstanceId.length !== 32 ||
    !/^[0-9a-f]{32}$/.test(previousInstanceId) ||
    typeof requestId !== "string" ||
    requestId.length === 0 ||
    requestId.length > 128
  ) {
    return null
  }

  let operationId = requestId
  if (requestId.length !== 36 || !CANONICAL_UUID.test(requestId)) {
    operationId = createHash("sha256").update(requestId, "utf8").digest("hex")
  }

  return {
    operationId,
    previousInstanceId,
  }
}

function recordObservation(scope, identity, stage, error) {
  try {
    const directory = path.join(scope.agentDir, "instance-control", "restart-diagnostics-v1")
    const bucket = identity.previousInstanceId.slice(0, 2)
    const observedAt = new Date().toISOString()
    ensurePrivateDirectory(directory, { create: true })
    writePrivateJson(path.join(directory, `${bucket}.json`), {
      ...identity,
      stage,
      observedAt,
      error,
    })
  } catch {
    // Diagnostics are best effort, not a prerequisite for graceful shutdown.
  }
}
