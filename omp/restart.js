import { createRequest } from "../protocol/index.js"

// Match the emergency observation deadline in cli/cmd/ompi/restart.go.
const EMERGENCY_OBSERVATION_TIMEOUT_MS = 30_000

export function observationSignal(signal, isEmergency) {
  if (!isEmergency) return signal
  return AbortSignal.any([signal, AbortSignal.timeout(EMERGENCY_OBSERVATION_TIMEOUT_MS)])
}

export function selfRestartMessage(isEmergency) {
  return isEmergency
    ? "Emergency restart accepted, not complete. Unsaved work may be lost. Observe relaunch from another terminal in the same profile and configuration."
    : "Restart accepted, not complete. OMP may still be settling work. From another terminal in the same profile and configuration, check `ompi control list --json`."
}

export async function requestWrapperRestart(runtime, { isEmergency = false } = {}) {
  if (!runtime) {
    throw new Error(
      "This OMP session is not managed by ompi. Start a fresh OMP session from an ompi launcher before using /ompi restart."
    )
  }
  if (runtime.launch?.canRestartWrapper !== true) {
    throw new Error(
      "This ompi launcher does not support restarting its native wrapper. Start a fresh OMP session from an updated ompi launcher before using /ompi restart."
    )
  }
  if (
    typeof runtime.instanceId !== "string" ||
    !runtime.launch.scope?.id ||
    typeof runtime.transport?.readRecords !== "function"
  ) {
    throw new Error(
      "Could not resolve this managed OMP instance. Start a fresh OMP session from an ompi launcher and retry."
    )
  }

  const records = await runtime.transport.readRecords()
  const record = records.find(
    (candidate) =>
      candidate.instanceId === runtime.instanceId && candidate.scope === runtime.launch.scope.id
  )
  if (!record) {
    throw new Error(
      "Could not find this managed OMP instance in its launch scope. Start a fresh OMP session from an ompi launcher and retry."
    )
  }

  const action = isEmergency ? "restart-now" : "restart-wrapper"
  const request = createRequest(runtime.instanceId, action)
  const response = await runtime.transport.request(record, request)
  if (!response.ok) {
    throw new Error(response.error.message)
  }
  if (
    response.data?.state !== "accepted" ||
    typeof response.data.operationId !== "string" ||
    (isEmergency && response.data.operationId !== request.requestId)
  ) {
    throw new Error("The managed OMP instance returned an invalid restart acknowledgement.")
  }
}
