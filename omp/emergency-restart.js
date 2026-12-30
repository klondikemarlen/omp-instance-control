import { randomBytes } from "node:crypto"
import { readFileSync, renameSync, rmSync, writeFileSync } from "node:fs"
import path from "node:path"

const CONTINUATION =
  "An operator interrupted this session for an emergency restart. In-memory work and unsent edits may have been lost. Review the persisted conversation and the actual state of any side effects before continuing the last unfinished user request. Do not repeat a completed or uncertain action; if there is no unfinished request, stop."

// Publish or revoke synchronously at the host's transition boundary. The owner
// must not observe an earlier session after the host starts switching away.
export function publishEmergencySession(state, ctx) {
  const { launch } = state
  if (!launch.emergencyInstanceId) return
  const canPublish =
    process.ppid === launch.pid &&
    (launch.supportsResumeOnlyEmergency === true || !launch.restartError) &&
    !state.exitRequestedSessionId &&
    !state.closing
  const sessionFile = canPublish ? ctx.sessionManager.getSessionFile() : undefined
  if (!sessionFile) {
    revokeEmergencySession(state)
    return
  }

  const sessionId = ctx.sessionManager.getSessionId()
  // Read by emergencySession in linux/emergency_restart.go.
  const witness = {
    version: 1,
    token: launch.token,
    scope: launch.scope.id,
    instanceId: state.instanceId,
    pid: process.pid,
    sessionId,
    sessionFile,
    conversation: state.conversation,
    cwd: ctx.cwd,
  }
  const filename = path.join(launch.directory, "emergency-session.json")
  const temporary = `${filename}.${randomBytes(8).toString("hex")}.tmp`
  writeFileSync(temporary, JSON.stringify(witness), { mode: 0o600, flag: "wx" })
  renameSync(temporary, filename)
  state.emergencySession = witness
}

export function revokeEmergencySession(state) {
  if (!state?.launch.emergencyInstanceId) return
  state.emergencySession = undefined
  rmSync(path.join(state.launch.directory, "emergency-session.json"), { force: true })
}

export function hasEmergencyGrace(state, ctx, operationId, expectedConversation) {
  if (!state.launch.emergencyInstanceId || process.ppid !== state.launch.pid) return false
  try {
    const permit = JSON.parse(
      readFileSync(path.join(state.launch.directory, "emergency-grace.json"), "utf8")
    )
    return (
      permit.version === 1 &&
      permit.operationId === operationId &&
      permit.token === state.launch.token &&
      permit.scope === state.launch.scope.id &&
      permit.instanceId === state.instanceId &&
      permit.pid === process.pid &&
      permit.sessionId === ctx.sessionManager.getSessionId() &&
      permit.sessionFile === ctx.sessionManager.getSessionFile() &&
      (expectedConversation === undefined || permit.conversation === expectedConversation) &&
      (permit.conversation === undefined || permit.conversation === state.conversation) &&
      permit.cwd === ctx.cwd
    )
  } catch {
    return false
  }
}

export function matchesEmergencyConversation(restart, ctx) {
  return (
    restart.emergencySessionId === ctx.sessionManager.getSessionId() &&
    restart.emergencySessionFile === ctx.sessionManager.getSessionFile() &&
    restart.emergencyCwd === ctx.cwd
  )
}

export function continueEmergencyRestart(pi, state, ctx) {
  const restart = state.launch.lastRestart
  if (!restart?.emergencySessionId) return
  if (
    !state.emergencySession ||
    !restart.operationId ||
    !restart.previousInstanceId ||
    restart.previousInstanceId === state.instanceId ||
    !matchesEmergencyConversation(restart, ctx) ||
    process.ppid !== state.launch.pid
  ) {
    ctx.ui.notify(
      "Emergency restart continuation withheld: replacement conversation not confirmed.",
      "error"
    )
    return
  }

  // OMP can rebind the adapter without creating a new native child. Claim
  // before dispatch, never after: an exception need not mean non-delivery.
  const claim = path.join(state.launch.directory, `emergency-${state.launch.token}.claim`)
  try {
    writeFileSync(claim, restart.operationId, { mode: 0o600, flag: "wx" })
  } catch (error) {
    if (error.code !== "EEXIST")
      ctx.ui.notify("Could not claim the restart continuation. Continue manually.", "error")
    return
  }
  try {
    pi.sendMessage(
      {
        customType: "ompi-emergency-continuation",
        content: CONTINUATION,
        display: true,
        details: { operationId: restart.operationId },
      },
      { triggerTurn: true, deliverAs: "followUp" }
    )
  } catch {
    ctx.ui.notify(
      "Restart continuation delivery is uncertain. Check the transcript; it will not be retried.",
      "error"
    )
  }
}
