import assert from "node:assert/strict"
import { mkdtempSync, rmSync, writeFileSync } from "node:fs"
import os from "node:os"
import path from "node:path"
import test from "node:test"

import {
  continueEmergencyRestart,
  hasEmergencyGrace,
  publishEmergencySession,
  revokeEmergencySession,
} from "../../omp/emergency-restart.js"

function replacement(t) {
  const directory = mkdtempSync(path.join(os.tmpdir(), "ompi-continuation-"))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const sessionFile = path.join(directory, "conversation.jsonl")
  const ctx = {
    cwd: directory,
    sessionManager: {
      getSessionId: () => "reopened",
      getSessionFile: () => sessionFile,
    },
    ui: { notify() {} },
  }
  const launch = {
    pid: process.ppid,
    directory,
    token: "a".repeat(32),
    scope: { id: "1".repeat(16) },
    canRestartWrapper: true,
    emergencyInstanceId: "b".repeat(32),
    lastRestart: {
      operationId: "operation",
      previousInstanceId: "c".repeat(32),
      emergencySessionId: "reopened",
      emergencySessionFile: sessionFile,
      emergencyCwd: directory,
    },
  }
  const state = { launch, instanceId: "d".repeat(32) }
  publishEmergencySession(state, ctx)
  return { ctx, state }
}

test("a different conversation cannot consume the emergency continuation", (t) => {
  const { state, ctx } = replacement(t)
  const submissions = []
  const api = { sendMessage: (message) => submissions.push(message) }
  const other = {
    ...ctx,
    sessionManager: { ...ctx.sessionManager, getSessionId: () => "different" },
  }

  continueEmergencyRestart(api, state, other)
  assert.deepEqual(submissions, [])
  continueEmergencyRestart(api, state, ctx)
  assert.deepEqual(
    submissions.map((message) => message.details),
    [{ operationId: "operation" }]
  )
})

test("a submission that throws after handoff is not repeated on adapter rebind", (t) => {
  const { state, ctx } = replacement(t)
  const submissions = []
  const api = {
    sendMessage(message, options) {
      submissions.push({ message, options })
      throw new Error("host disconnected after submission")
    },
  }
  continueEmergencyRestart(api, state, ctx)
  revokeEmergencySession(state)
  const rebound = { launch: state.launch, instanceId: "e".repeat(32) }
  publishEmergencySession(rebound, ctx)
  continueEmergencyRestart(api, rebound, ctx)

  assert.deepEqual(
    submissions.map((submission) => submission.options),
    [{ triggerTurn: true, deliverAs: "followUp" }]
  )
  assert.match(submissions[0].message.content, /Do not repeat a completed or uncertain action/)
})

test("an emergency grace permit cannot follow a session switch or authorize a later operation", (t) => {
  const { state, ctx } = replacement(t)
  const operationId = "accepted"
  writeFileSync(
    path.join(state.launch.directory, "emergency-grace.json"),
    JSON.stringify({ ...state.emergencySession, operationId })
  )
  assert.equal(hasEmergencyGrace(state, ctx, operationId), true)
  assert.equal(hasEmergencyGrace(state, ctx, "unrelated"), false)

  revokeEmergencySession(state)
  const next = {
    ...ctx,
    sessionManager: { ...ctx.sessionManager, getSessionFile: () => "/another/session" },
  }
  publishEmergencySession(state, next)
  assert.equal(hasEmergencyGrace(state, next, operationId), false)
})
