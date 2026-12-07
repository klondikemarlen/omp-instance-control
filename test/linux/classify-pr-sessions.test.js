import assert from "node:assert/strict"
import { access, mkdtemp, readFile, rm, symlink, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import path from "node:path"
import test from "node:test"

import { classifyPRSessions } from "../../linux/classify-pr-sessions.js"

const url = "https://github.com/example/project/pull/42"
const updatedAt = "2026-12-04T00:00:00.000Z"

function candidate(index, snippets) {
  return {
    sessionId: `saved-session-${index}`,
    cwd: `/private/project-${index}`,
    updatedAt,
    sessionFile: `/private/transcripts/${index}.jsonl`,
    snippets,
  }
}

async function stubOMP(t, response) {
  const root = await mkdtemp(path.join(tmpdir(), "ompi-classifier-stub-"))
  t.after(() => rm(root, { recursive: true, force: true }))
  const executable = path.join(root, "omp-stub.mjs")
  const calls = path.join(root, "calls.jsonl")
  await writeFile(
    executable,
    `#!${process.execPath}
import { appendFileSync, readFileSync, statSync } from "node:fs"
const argv = process.argv.slice(2)
const cwd = process.cwd()
const cwdMode = statSync(cwd).mode & 0o777
const input = readFileSync(0, "utf8")
const request = JSON.parse(input)
const config = readFileSync(argv.find(arg => arg.startsWith("--config=")).slice("--config=".length), "utf8")
const profile = process.env.OMP_PROFILE
const agentDir = process.env.PI_CODING_AGENT_DIR
appendFileSync(${JSON.stringify(calls)}, JSON.stringify({ argv, cwd, cwdMode, input, config, profile, agentDir }) + "\\n")
${response}
`,
    { mode: 0o700 }
  )
  return {
    root,
    executable,
    env: { ...process.env, OMP_INSTANCE_CONTROL_OMP: executable },
    async calls() {
      const log = await readFile(calls, "utf8")
      return log
        .trimEnd()
        .split("\n")
        .map((line) => JSON.parse(line))
    },
  }
}

test("when matches share a role, lookup preserves distinct summaries with their local identities and order", async (t) => {
  // Arrange
  const candidates = [
    candidate(0, ["Assistant: The new checkout tests are now passing locally."]),
    candidate(1, ["User: /ompi work resume https://github.com/example/project/pull/42"]),
    candidate(2, ["Assistant: Lease renewal can race with expiry in this PR."]),
    candidate(3, ["Assistant: I opened this pull request."]),
    candidate(4, ["Assistant: Fixed stale cache keys when retrying the changed request."]),
  ]
  const stub = await stubOMP(
    t,
    `console.log(JSON.stringify([
      { index: 4, kind: "worked", summary: "Fixed retry cache keys" },
      { index: 3, kind: "created", summary: "Opened the pull request" },
      { index: 2, kind: "reviewed", summary: "Found an expiry race in lease renewal" },
      { index: 0, kind: "worked", summary: "Fixed the checkout test failures" },
    ]))`
  )

  // Act
  const matches = await classifyPRSessions(
    { agentDir: path.join(stub.root, "profile"), profile: "release-work", url, candidates },
    { env: stub.env }
  )

  // Assert
  assert.deepEqual(matches, [
    {
      sessionId: "saved-session-0",
      cwd: "/private/project-0",
      updatedAt,
      evidence: "Worked on this pull request",
      summary: "Fixed the checkout test failures",
    },
    {
      sessionId: "saved-session-2",
      cwd: "/private/project-2",
      updatedAt,
      evidence: "Reviewed this pull request",
      summary: "Found an expiry race in lease renewal",
    },
    {
      sessionId: "saved-session-3",
      cwd: "/private/project-3",
      updatedAt,
      evidence: "Created this pull request",
      summary: "Opened the pull request",
    },
    {
      sessionId: "saved-session-4",
      cwd: "/private/project-4",
      updatedAt,
      evidence: "Worked on this pull request",
      summary: "Fixed retry cache keys",
    },
  ])
  const [call] = await stub.calls()
  assert.deepEqual(JSON.parse(call.input), {
    url,
    candidates: [
      { index: 0, snippets: candidates[0].snippets },
      { index: 1, snippets: candidates[1].snippets },
      { index: 2, snippets: candidates[2].snippets },
      { index: 3, snippets: candidates[3].snippets },
      { index: 4, snippets: candidates[4].snippets },
    ],
  })
  assert.ok(
    !call.argv.some(
      (arg) => arg.includes(url) || /^--(?:model|provider|tools|resume)(?:=|$)/.test(arg)
    )
  )
  assert.equal(call.profile, "release-work")
  assert.ok(call.config.includes("advisor:\n  enabled: false"))
  assert.ok(call.config.includes("telemetry:\n  otlpExportEnabled: false"))

  for (const flag of [
    "--print",
    "--no-session",
    "--no-tools",
    "--no-extensions",
    "--no-skills",
    "--no-rules",
    "--no-context-files",
    "--profile=release-work",
    `--cwd=${call.cwd}`,
  ]) {
    assert.ok(call.argv.includes(flag), `missing headless argument ${flag}`)
  }
  assert.notEqual(call.cwd, process.cwd())
  assert.equal(call.cwdMode, 0o700)
  await assert.rejects(access(call.cwd), { code: "ENOENT" })
})

test("when no candidates exist, lookup needs no OMP executable", async () => {
  // Arrange
  const options = { env: { OMP_INSTANCE_CONTROL_OMP: "/missing-omp" } }

  // Act
  const matches = await classifyPRSessions({ profile: "default", url, candidates: [] }, options)

  // Assert
  assert.deepEqual(matches, [])
})

test("when OMP on PATH reports no matches, lookup returns an empty list", async (t) => {
  // Arrange
  const stub = await stubOMP(t, `console.log("[]")`)
  await symlink(stub.executable, path.join(stub.root, "omp"))

  // Act
  const matches = await classifyPRSessions(
    {
      agentDir: path.join(stub.root, "agent"),
      profile: "default",
      url,
      candidates: [candidate(0, ["User: What is the status of the PR?"])],
    },
    { env: { PATH: stub.root } }
  )

  // Assert
  assert.deepEqual(matches, [])
  const [call] = await stub.calls()
  assert.equal(call.agentDir, path.join(stub.root, "agent"))
})

test("when evidence spans multiple batches, lookup bounds each request without losing candidates", async (t) => {
  // Arrange
  const stub = await stubOMP(
    t,
    `console.log(JSON.stringify(request.candidates.map(({ index }) => ({
      index, kind: "worked", summary: "更新了测试"
    }))))`
  )
  const candidates = Array.from({ length: 22 }, (_, index) => {
    const snippets = index < 17 ? ["short"] : Array(10).fill("界".repeat(640))
    return candidate(index, snippets)
  })

  // Act
  const matches = await classifyPRSessions(
    { agentDir: path.join(stub.root, "agent"), profile: "default", url, candidates },
    { env: stub.env }
  )

  // Assert
  assert.deepEqual(
    matches.map(({ sessionId, summary }) => [sessionId, summary]),
    candidates.map(({ sessionId }) => [sessionId, "更新了测试"])
  )
  for (const { input } of await stub.calls()) {
    assert.ok(JSON.parse(input).candidates.length <= 16)
    assert.ok(Buffer.byteLength(input) <= 48 * 1024)
  }
})

test("when OMP returns invalid decisions, lookup fails instead of reporting no match", async (t) => {
  // Arrange
  const validDecision = { index: 0, kind: "worked", summary: "Fixed checkout failures" }
  const invalidResponses = [
    ["invalid JSON containing private output", "private model output", "did not return valid JSON"],
    [
      "an object instead of an array",
      JSON.stringify(validDecision),
      "returned an invalid decision list",
    ],
    ["an out-of-range index", JSON.stringify([{ ...validDecision, index: 1 }])],
    ["a string index", JSON.stringify([{ ...validDecision, index: "0" }])],
    ["an unknown kind", JSON.stringify([{ ...validDecision, kind: "arbitrary claim" }])],
    ["an extra key", JSON.stringify([{ ...validDecision, sessionId: "forged" }])],
    ["a duplicate index", JSON.stringify([validDecision, { ...validDecision, kind: "reviewed" }])],
  ]

  for (const [description, response, reason = "returned an invalid decision"] of invalidResponses) {
    await t.test(description, async (t) => {
      const stub = await stubOMP(t, `console.log(${JSON.stringify(response)})`)

      // Act / Assert
      await assert.rejects(
        classifyPRSessions(
          {
            agentDir: path.join(stub.root, "agent"),
            profile: "default",
            url,
            candidates: [candidate(0, ["Assistant: I reviewed the PR."])],
          },
          { env: stub.env }
        ),
        { message: `OMP PR classifier ${reason}.` }
      )
    })
  }
})

test("when a match has no safe summary, lookup rejects it without displaying model output", async (t) => {
  const invalidSummaries = [
    ["missing", undefined],
    ["non-string", ["private model output"]],
    ["empty", ""],
    ["without letters", "..."],
    ["untrimmed", " private model output "],
    ["over the UTF-8 byte limit", `Fixed ${"界".repeat(52)}`],
    ["line break", "Private model\noutput"],
    ["terminal escape", "Private model\u001b[2J output"],
    ["bidirectional override", "Private model\u202e output"],
    ["Unicode line separator", "Private model\u2028 output"],
    ["unpaired surrogate", "Private model\uD800 output"],
  ]
  for (const [description, summary] of invalidSummaries) {
    await t.test(description, async (t) => {
      // Arrange
      const response = JSON.stringify([{ index: 0, kind: "reviewed", summary }])
      const stub = await stubOMP(t, `console.log(${JSON.stringify(response)})`)

      // Act / Assert
      await assert.rejects(
        classifyPRSessions(
          {
            agentDir: path.join(stub.root, "agent"),
            profile: "default",
            url,
            candidates: [candidate(0, ["Private transcript content"])],
          },
          { env: stub.env }
        ),
        { message: "OMP PR classifier returned an invalid decision." }
      )
    })
  }
})

test("when OMP exits unsuccessfully, lookup reports the failure without child diagnostics", async (t) => {
  // Arrange
  const stub = await stubOMP(
    t,
    `console.log("[]"); console.error("private details"); process.exitCode = 7`
  )

  // Act / Assert
  await assert.rejects(
    classifyPRSessions(
      {
        agentDir: path.join(stub.root, "agent"),
        profile: "default",
        url,
        candidates: [candidate(0, ["private details"])],
      },
      { env: stub.env }
    ),
    { message: "OMP PR classifier failed (exit 7). Check the selected OMP profile." }
  )
})

test("when OMP stalls, lookup fails at its deadline", async (t) => {
  // Arrange
  const stub = await stubOMP(t, `setInterval(() => {}, 1000)`)

  // Act / Assert
  await assert.rejects(
    classifyPRSessions(
      {
        agentDir: path.join(stub.root, "agent"),
        profile: "default",
        url,
        candidates: [candidate(0, ["Assistant: I reviewed the PR."])],
      },
      { env: stub.env, timeoutMs: 150 }
    ),
    { message: "OMP PR classifier timed out." }
  )
})
