import { createHash } from "node:crypto"
import path from "node:path"

import { PROTOCOL_VERSION, validateInstanceId } from "../protocol/index.js"
import {
  assertExistingPrivateDirectory,
  assertPrivateFile,
  readPrivateJson,
} from "./private-files.js"
import { writePrivateMarker } from "./restart-markers.js"

// Match the launch-local acceptance marker and private runtime receipt in restart_exit.go.
const ACCEPTED_MARKER = "restart-accepted.json"
const RESTART_EXIT_DIRECTORY = "restart-exits-v1"
const RESTART_EXIT_TTL_MS = 24 * 60 * 60 * 1000

// Persist correlation before acknowledging, even if the host never reaches teardown.
export function recordRestartAccepted(launch, operationId, instanceId) {
  if (process.ppid !== launch.pid) return

  writePrivateMarker(launch, ACCEPTED_MARKER, {
    version: PROTOCOL_VERSION,
    token: launch.token,
    scope: launch.scope.id,
    instanceId,
    pid: process.pid,
    operationId,
  })
}

export function createRestartExitReader(scope, directory) {
  const receipts = path.join(directory, RESTART_EXIT_DIRECTORY)

  return async function restartExited(instanceId, operationId) {
    if (typeof operationId !== "string" || operationId.length === 0 || operationId.length > 128) {
      return false
    }

    try {
      validateInstanceId(instanceId)
      const operationDigest = createHash("sha256").update(operationId).digest("hex")
      const file = path.join(receipts, `${instanceId}-${operationDigest}.json`)
      const info = await assertPrivateFile(file)
      if (!info || info.size > 1024) return false

      const ageMs = Date.now() - Math.floor(info.mtimeMs)
      if (ageMs < 0 || ageMs >= RESTART_EXIT_TTL_MS) return false

      await assertExistingPrivateDirectory(receipts)
      const receipt = await readPrivateJson(file)
      return (
        receipt?.version === PROTOCOL_VERSION &&
        Object.keys(receipt).length === 4 &&
        receipt.scope === scope.id &&
        receipt.instanceId === instanceId &&
        receipt.operationId === operationId
      )
    } catch {
      // Missing or unsafe evidence is not a completed exit.
      return false
    }
  }
}
