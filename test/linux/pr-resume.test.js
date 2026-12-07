import assert from "node:assert/strict"
import { execFileSync, spawnSync } from "node:child_process"
import {
  appendFile,
  chmod,
  link,
  mkdir,
  mkdtemp,
  readFile,
  rm,
  stat,
  symlink,
  utimes,
  writeFile as writeJournalFile,
} from "node:fs/promises"
import { tmpdir } from "node:os"
import path from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"

import registerPRResumePrompt from "../../linux/pr-resume-prompt.js"
import {
  findPRSessionByTitle,
  findPRSessions,
  findResumeCandidates,
  normalizePRResumeURL,
  revalidateResumeCandidate,
} from "../../linux/pr-resume.js"
import { getScope } from "../../protocol/index.js"

const prURL = "https://github.com/example/project/pull/42"
const timestamp = "2026-11-25T00:00:00.000Z"
const filename = (id) => `2026-11-25T00-00-00-000Z_${id}.jsonl`
const titleFinder = fileURLToPath(new URL("../../linux/find-pr-session-title.js", import.meta.url))
const matchingID = "0197f412-3c4d-7123-8f90-1234567890ab"
const otherID = "0197f412-3c4d-7123-8f90-1234567890ac"

function writeFile(file, content) {
  return writeJournalFile(file, content, {
    mode: 0o600,
  })
}

async function createFixture(t) {
  const root = await mkdtemp(path.join(tmpdir(), "ompi-pr-resume-"))
  t.after(() => rm(root, { recursive: true, force: true }))
  const env = {
    HOME: root,
  }
  const scope = getScope({
    env,
  })
  const bucket = path.join(scope.agentDir, "sessions", "-project")
  const cwd = path.join(root, "project")
  await mkdir(bucket, {
    mode: 0o700,
    recursive: true,
  })
  await mkdir(cwd)
  return {
    bucket,
    cwd,
    env,
    root,
    scope,
  }
}

function sessionHeader(id, cwd, fields = {}) {
  return {
    type: "session",
    version: 3,
    id,
    timestamp,
    cwd,
    ...fields,
  }
}

function messageEntry(id, parentId, message) {
  return {
    type: "message",
    id,
    parentId,
    timestamp,
    message,
  }
}

function assistantStatus(text) {
  return messageEntry("status", null, {
    role: "assistant",
    stopReason: "stop",
    content: [{ type: "text", text }],
  })
}

function userMessage(text) {
  return messageEntry("request", null, {
    role: "user",
    content: [{ type: "text", text }],
  })
}

function creationCall(
  command = "gh pr create --draft --title 'Title; still one argument' --body 'Fixes #17'"
) {
  return messageEntry("call", null, {
    role: "assistant",
    stopReason: "toolUse",
    content: [
      {
        type: "toolCall",
        name: "bash",
        id: "create-pr",
        arguments: {
          command,
        },
      },
    ],
  })
}

function creationResult(text = prURL, fields = {}, parentId = "call") {
  return messageEntry("result", parentId, {
    role: "toolResult",
    toolName: "bash",
    toolCallId: "create-pr",
    isError: false,
    content: [
      {
        type: "text",
        text,
      },
    ],
    ...fields,
  })
}

function transferNotice(details) {
  return {
    type: "custom_message",
    customType: "session-transfer",
    content: "Private transfer notice",
    details,
  }
}

function jsonl(...records) {
  return `${records.map((record) => JSON.stringify(record)).join("\n")}\n`
}

test("when multiple transcripts record PR creation, lookup lists both by activity without exposing titles", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const historical = path.join(bucket, filename("historical"))
  const recent = path.join(bucket, filename("recent"))
  const title = JSON.stringify({
    type: "title",
    v: 1,
    title: `Private title mentioning ${prURL}`,
    updatedAt: timestamp,
    pad: "",
  }).padEnd(255)
  const olderActivity = new Date(timestamp)
  const latestActivity = new Date("2026-11-25T01:00:00.000Z")
  const result = creationResult(
    [
      "Warning: 1 uncommitted change",
      "Creating draft pull request for feature into main in Example/Project",
      "https://github.com/Example/Project/pull/42",
      "",
      "Wall time: 1.23 seconds",
    ].join("\n"),
    {
      details: {
        wallTimeNoticeEmitted: true,
        wallTimeMs: 1234,
      },
    }
  )
  await writeFile(
    historical,
    `${title}\n${jsonl(sessionHeader("historical", cwd), creationCall(), result)}`
  )
  await utimes(historical, olderActivity, olderActivity)
  await writeFile(recent, jsonl(sessionHeader("recent", cwd), creationCall(), creationResult()))
  await utimes(recent, latestActivity, latestActivity)

  // Act
  const candidates = await findResumeCandidates(scope, prURL, cwd)

  // Assert
  assert.deepEqual(candidates, [
    {
      sessionId: "recent",
      sessionFile: recent,
      cwd,
      evidence: "Created this pull request",
      updatedAt: latestActivity.toISOString(),
    },
    {
      sessionId: "historical",
      sessionFile: historical,
      cwd,
      evidence: "Created this pull request",
      updatedAt: olderActivity.toISOString(),
    },
  ])
})

test("when a transcript only mentions the PR or lacks a successful creation, lookup excludes it", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const mention = messageEntry("call", null, {
    role: "assistant",
    content: [
      {
        type: "text",
        text: `I created ${prURL} using gh pr create`,
      },
    ],
  })
  const unsuccessful = [
    ["assistant-mention", mention, creationResult()],
    ["read-existing", creationCall("gh pr view --json url"), creationResult()],
    ["quoted-command", creationCall('echo "gh pr create"'), creationResult()],
    ["conditional", creationCall(`gh pr create || echo '${prURL}'`), creationResult()],
    ["compound", creationCall(`gh pr create; printf '%s\\n' '${prURL}'`), creationResult()],
    ["command-substitution", creationCall('gh pr create --body "$(cat body)"'), creationResult()],
    ["web-preview", creationCall("gh pr create --'web'"), creationResult()],
    ["dry-run", creationCall("gh pr create --dry-run"), creationResult()],
    ["not-executed", creationCall()],
    [
      "uncorrelated",
      creationCall(),
      creationResult(prURL, {
        toolCallId: "a-different-call",
      }),
    ],
    ["different-branch", creationCall(), creationResult(prURL, {}, "a-different-parent")],
    [
      "different-tool",
      creationCall(),
      creationResult(prURL, {
        toolName: "read",
      }),
    ],
    [
      "error",
      creationCall(),
      creationResult(prURL, {
        isError: true,
      }),
    ],
    [
      "nonzero-exit",
      creationCall(),
      creationResult(prURL, {
        details: {
          exitCode: 1,
        },
      }),
    ],
    ["different-pr", creationCall(), creationResult("https://github.com/example/project/pull/420")],
    ["merged-output", creationCall(), creationResult(`Pull request already exists:\n${prURL}`)],
    ["multiple-urls", creationCall(), creationResult(`${prURL}\n${prURL}0`)],
    [
      "unstructured",
      creationCall(),
      creationResult(prURL, {
        content: prURL,
      }),
    ],
  ]
  for (const [id, ...records] of unsuccessful) {
    await writeFile(path.join(bucket, filename(id)), jsonl(sessionHeader(id, cwd), ...records))
  }

  // Act
  const candidates = await findResumeCandidates(scope, prURL, cwd)

  // Assert
  assert.deepEqual(candidates, [])
})

test("when the journal header does not match its file identity, lookup excludes its creation records", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const recycled = path.join(bucket, filename("recycled"))
  const malformed = path.join(bucket, filename("malformed"))
  await writeFile(
    recycled,
    jsonl(sessionHeader("some-other-id", cwd), creationCall(), creationResult())
  )
  const shortTitle = {
    type: "title",
    v: 1,
  }
  await writeFile(
    malformed,
    jsonl(shortTitle, sessionHeader("malformed", cwd), creationCall(), creationResult())
  )

  // Act
  const candidates = await findResumeCandidates(scope, prURL, cwd)

  // Assert
  assert.deepEqual(candidates, [])
})

test("when creation evidence belongs to another directory, lookup and revalidation exclude it here", async (t) => {
  // Arrange
  const { bucket, cwd, root, scope } = await createFixture(t)
  const sessionFile = path.join(bucket, filename("other-project"))
  const otherCwd = path.join(root, "other-project")
  await writeFile(
    sessionFile,
    jsonl(sessionHeader("other-project", otherCwd), creationCall(), creationResult())
  )

  // Act
  const candidates = await findResumeCandidates(scope, prURL, cwd)
  const [candidate] = await findResumeCandidates(scope, prURL, otherCwd)
  const revalidated = await revalidateResumeCandidate(scope, prURL, candidate, cwd)

  // Assert
  assert.deepEqual(candidates, [])
  assert.equal(candidate.sessionFile, sessionFile)
  assert.equal(candidate.cwd, otherCwd)
  assert.equal(revalidated, null)
})

test("when sibling worktrees contain PR work, archive search returns their identities and bounded evidence", async (t) => {
  // Arrange
  const { bucket, cwd, root, scope } = await createFixture(t)
  const worktreeBucket = path.join(path.dirname(bucket), "-project-worktrees-fix")
  const worktreeCwd = path.join(root, "example", "project-worktrees", "issue-42-fix")
  await mkdir(worktreeBucket, { mode: 0o700 })
  await mkdir(worktreeCwd, { recursive: true })

  const relatedID = "0197f412-3c4d-7123-8f90-1234567890ab"
  const relatedJournal = path.join(worktreeBucket, filename(relatedID))
  const createdJournal = path.join(bucket, filename("creator"))
  await writeFile(
    relatedJournal,
    jsonl(
      sessionHeader(relatedID, worktreeCwd),
      userMessage("Check whether the patch handles expired leases."),
      assistantStatus(
        "Reviewed the lease handling and found an uncovered race. Private review detail."
      )
    )
  )
  await writeFile(
    createdJournal,
    jsonl(sessionHeader("creator", cwd), creationCall(), creationResult())
  )
  await chmod(path.dirname(bucket), 0o775)
  await chmod(bucket, 0o775)
  await chmod(worktreeBucket, 0o775)
  await chmod(relatedJournal, 0o664)
  await chmod(createdJournal, 0o664)
  const relatedActivity = new Date("2026-11-25T01:00:00.000Z")
  const createdActivity = new Date(timestamp)
  await utimes(relatedJournal, relatedActivity, relatedActivity)
  await utimes(createdJournal, createdActivity, createdActivity)

  // Act
  const candidates = await findPRSessions(scope, prURL)
  const interactiveMatches = await findResumeCandidates(scope, prURL, cwd)

  // Assert
  assert.deepEqual(
    candidates.sort((left, right) => left.sessionId.localeCompare(right.sessionId)),
    [
      {
        sessionId: relatedID,
        sessionFile: relatedJournal,
        cwd: worktreeCwd,
        updatedAt: relatedActivity.toISOString(),
        excerpts: [
          {
            text: "Journal: checkout path identifies worktree #42 in example/project.",
            timestamp: null,
          },
          { text: "User: Check whether the patch handles expired leases.", timestamp },
          {
            text: "Assistant: Reviewed the lease handling and found an uncovered race. Private review detail.",
            timestamp,
          },
        ],
      },
      {
        sessionId: "creator",
        sessionFile: createdJournal,
        cwd,
        updatedAt: createdActivity.toISOString(),
        excerpts: [
          { text: `Journal: a successful gh pr create result returned ${prURL}.`, timestamp },
        ],
      },
    ]
  )
  assert.deepEqual(interactiveMatches, [])
})

test("when the agent directory is shared, shell lookup rejects group-writable journals", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const sessionFile = path.join(bucket, filename("group-writable"))
  await writeFile(
    sessionFile,
    jsonl(sessionHeader("group-writable", cwd), creationCall(), creationResult())
  )
  await chmod(scope.agentDir, 0o750)
  await chmod(sessionFile, 0o664)

  // Act
  const candidates = await findPRSessions(scope, prURL)

  // Assert
  assert.deepEqual(candidates, [])
})

test("when the session archive is unsafe, shell lookup reports that it could not search", async (t) => {
  // Arrange
  const { bucket, scope } = await createFixture(t)
  await chmod(path.dirname(bucket), 0o777)

  // Act / Assert
  await assert.rejects(findPRSessions(scope, prURL), /Cannot access a safe session archive/)
})

test("when a private agent directory contains world-writable entries, shell lookup excludes them", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const sessionFile = path.join(bucket, filename("world-writable"))
  await writeFile(
    sessionFile,
    jsonl(sessionHeader("world-writable", cwd), creationCall(), creationResult())
  )
  const modeCases = [
    ["worktree bucket", bucket, 0o775, 0o777],
    ["journal", sessionFile, 0o664, 0o666],
  ]

  for (const [label, target, acceptedMode, rejectedMode] of modeCases) {
    await t.test(label, async () => {
      // Act
      await chmod(target, rejectedMode)
      const candidates = await findPRSessions(scope, prURL)

      // Assert
      assert.deepEqual(candidates, [])
      await chmod(target, acceptedMode)
    })
  }
})

test("when only unrelated references or tool output match, lookup excludes the conversation", async (t) => {
  // Arrange
  const { bucket, root, scope } = await createFixture(t)
  const cwd = path.join(root, "example", "project")
  const differentCwd = path.join(root, "another-owner", "project")
  const lookalikeWorktree = path.join(root, "example", "project-copy-worktrees", "issue-42-fix")
  const unrelated = [
    ["other-owner", differentCwd, userMessage("Please check PR #42 and fix the lease race.")],
    ["lookalike-worktree", lookalikeWorktree, userMessage("Please fix the lease race for PR #42.")],
    [
      "other-repository",
      cwd,
      userMessage("Implement the requested changes for example/project-copy#42."),
    ],
    [
      "other-qualified-pr",
      cwd,
      assistantStatus("Reviewed PR #42: https://github.com/another-owner/project/pull/42."),
    ],
    ["other-number", cwd, assistantStatus(`Validated changes for ${prURL}0.`)],
    [
      "contrary-worktree",
      path.join(root, "example", "project-worktrees", "issue-42-fix"),
      userMessage(`Review the following patch. ${"Background. ".repeat(100)}See PR #99.`),
      assistantStatus("Found and fixed a regression in the patch."),
    ],
    ["tool-output", cwd, creationCall("gh pr view --json url"), creationResult()],
  ]
  for (const [id, directory, ...records] of unrelated) {
    await writeFile(
      path.join(bucket, filename(id)),
      jsonl(sessionHeader(id, directory), ...records)
    )
  }

  // Act
  const candidates = await findPRSessions(scope, prURL)

  // Assert
  assert.deepEqual(candidates, [])
})

test("when a conversation references the target PR, lookup includes adjacent work context", async (t) => {
  // Arrange
  const { bucket, root, cwd, scope } = await createFixture(t)
  const repositoryCwd = path.join(root, "example", "project")
  const siblingCwd = path.join(root, "example", "project-worktrees", "issue-17-fix")
  const references = [
    [cwd, "Please review https://github.com/EXAMPLE/Project/issues/42."],
    [cwd, "Please review Example/Project#42."],
    [cwd, "Please review the /workspace/example/project-worktrees/issue-42-fix checkout."],
    [repositoryCwd, "Please review PR #42."],
    [siblingCwd, "Check whether PR #42 also needs this fix."],
  ]
  for (const [index, [directory, request]] of references.entries()) {
    const id = `conversation-${index}`
    await writeFile(
      path.join(bucket, filename(id)),
      jsonl(
        sessionHeader(id, directory),
        assistantStatus("Previous request was about something else."),
        userMessage(request),
        assistantStatus("Review reproduced the lease race; the retry path bypasses expiry.")
      )
    )
  }

  // Act
  const candidates = await findPRSessions(scope, prURL)

  // Assert
  assert.deepEqual(
    Object.fromEntries(candidates.map(({ sessionId, excerpts }) => [sessionId, excerpts])),
    Object.fromEntries(
      references.map(([, request], index) => [
        `conversation-${index}`,
        [
          { text: `User: ${request}`, timestamp },
          {
            text: "Assistant: Review reproduced the lease race; the retry path bypasses expiry.",
            timestamp,
          },
        ],
      ])
    )
  )
})

test("when PR work appears late in a large journal, lookup returns bounded excerpts", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const sessionFile = path.join(bucket, filename("large-session"))
  const oversized = userMessage("Unrelated output ".repeat(40_000))
  const largeAnchor = `A preamble. ${"x".repeat(3000)}\nReview ${prURL} for the lease race.`
  await writeFile(
    sessionFile,
    jsonl(
      sessionHeader("large-session", cwd),
      ...Array(6).fill(oversized),
      userMessage(largeAnchor),
      assistantStatus("Found and fixed the expiry race.")
    )
  )

  // Act
  const [candidate] = await findPRSessions(scope, prURL)

  // Assert
  assert.equal(candidate.sessionId, "large-session")
  assert.equal(candidate.excerpts.length, 2)
  assert.ok(candidate.excerpts[0].text.includes(`Review ${prURL} for the lease race.`))
  assert.ok(candidate.excerpts[0].text.length <= 560)
  assert.deepEqual(candidate.excerpts[1], {
    text: "Assistant: Found and fixed the expiry race.",
    timestamp,
  })
})

test("when forks and continuations have native session identities, only shell lookup accepts them", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  for (const [id, fields] of [
    ["fork", { parentSession: "source" }],
    ["continuation", { continuationOf: "source" }],
    ["-looks-like-a-flag", { continuationOf: "source" }],
  ]) {
    await writeFile(
      path.join(bucket, filename(id)),
      jsonl(sessionHeader(id, cwd, fields), creationCall(), creationResult())
    )
  }

  // Act
  const shellMatches = await findPRSessions(scope, prURL)
  const slashMatches = await findResumeCandidates(scope, prURL, cwd)

  // Assert
  assert.deepEqual(shellMatches.map(({ sessionId }) => sessionId).sort(), ["continuation", "fork"])
  assert.deepEqual(slashMatches, [])
})

test("when journals cross a storage boundary, lookup excludes them from the current profile", async (t) => {
  // Arrange
  const { bucket, cwd, env, scope } = await createFixture(t)
  const other = getScope({
    env,
    profile: "other",
  })
  const otherBucket = path.join(other.agentDir, "sessions", "-project")
  const artifact = path.join(bucket, "2026-11-25T00-00-00-000Z_parent", "agent")
  const foreign = path.join(otherBucket, filename("foreign"))
  const nested = path.join(artifact, filename("subprocess"))
  const symlinked = path.join(bucket, filename("foreign"))
  const hardlinked = path.join(bucket, filename("hardlinked"))
  const outsideHardlink = path.join(otherBucket, filename("hardlinked"))
  const readOnly = path.join(bucket, filename("readonly"))
  const chrome = path.join(bucket, filename("chrome"))
  await mkdir(otherBucket, {
    mode: 0o700,
    recursive: true,
  })
  await mkdir(artifact, {
    mode: 0o700,
    recursive: true,
  })
  for (const [id, file] of [
    ["foreign", foreign],
    ["subprocess", nested],
    ["hardlinked", outsideHardlink],
    ["readonly", readOnly],
  ]) {
    await writeFile(file, jsonl(sessionHeader(id, cwd), creationCall(), creationResult()))
  }
  const chromeHeader = sessionHeader("chrome", cwd, {
    origin: "chrome",
  })
  await writeFile(chrome, jsonl(chromeHeader, creationCall(), creationResult()))
  await chmod(readOnly, 0o400)
  await symlink(foreign, symlinked)
  await symlink(otherBucket, path.join(path.dirname(bucket), "-alias"))
  await link(outsideHardlink, hardlinked)

  // Act
  const matches = await findResumeCandidates(scope, prURL, cwd)
  const otherMatches = await findResumeCandidates(other, prURL, cwd)
  const headlessMatches = await findPRSessions(scope, prURL)

  // Assert
  assert.deepEqual(matches, [])
  assert.deepEqual(headlessMatches, [])
  assert.deepEqual(
    otherMatches.map(({ sessionId }) => sessionId),
    ["foreign"]
  )
})

test("when a large message precedes PR creation, the original conversation is found", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const sessionFile = path.join(bucket, filename("long-session"))
  const largeMessage = messageEntry("earlier", null, {
    role: "user",
    content: "x".repeat(600 * 1024),
  })
  await writeFile(
    sessionFile,
    jsonl(sessionHeader("long-session", cwd), largeMessage, creationCall(), creationResult())
  )

  // Act
  const [candidate] = await findResumeCandidates(scope, prURL, cwd)

  // Assert
  assert.equal(candidate.sessionId, "long-session")
  assert.equal(candidate.evidence, "Created this pull request")
})

test("when an older journal lacks tree IDs, ordered tool results identify PR creation", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const sessionFile = path.join(bucket, filename("legacy"))
  const header = sessionHeader("legacy", cwd, {
    version: undefined,
  })
  const call = messageEntry(undefined, undefined, creationCall().message)
  const result = messageEntry(undefined, undefined, creationResult().message)
  await writeFile(sessionFile, jsonl(header, call, result))

  // Act
  const [candidate] = await findResumeCandidates(scope, prURL, cwd)

  // Assert
  assert.equal(candidate.sessionId, "legacy")
  assert.equal(candidate.evidence, "Created this pull request")
})

test("when a selected transcript moves or disappears, revalidation rejects its stale identity", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const sessionFile = path.join(bucket, filename("selected"))
  const original = jsonl(sessionHeader("selected", cwd), creationCall(), creationResult())
  await writeFile(sessionFile, original)
  // Act
  const [candidate] = await findResumeCandidates(scope, prURL, cwd)
  // Assert
  assert.deepEqual(await revalidateResumeCandidate(scope, prURL, candidate, cwd), candidate)

  const departed = transferNotice({
    kind: "departed",
    to: "another-machine",
  })
  await appendFile(sessionFile, jsonl(departed))
  assert.equal(await revalidateResumeCandidate(scope, prURL, candidate, cwd), null)
  assert.deepEqual(await findResumeCandidates(scope, prURL, cwd), [])
  assert.deepEqual(await findPRSessions(scope, prURL), [])

  const arrived = transferNotice({
    kind: "arrived",
    fromCwd: "/another-machine/project",
    cwd,
  })
  await appendFile(sessionFile, jsonl(arrived))
  const returned = await revalidateResumeCandidate(scope, prURL, candidate, cwd)
  assert.equal(returned?.sessionId, "selected")

  const forked = transferNotice({
    kind: "forked",
    source: "old-session",
    to: "remote",
  })
  await appendFile(sessionFile, jsonl(forked))
  assert.equal(await revalidateResumeCandidate(scope, prURL, candidate, cwd), null)

  await writeFile(
    sessionFile,
    jsonl(sessionHeader("selected", path.join(cwd, "moved")), creationCall(), creationResult())
  )
  assert.equal(await revalidateResumeCandidate(scope, prURL, candidate, cwd), null)

  await writeFile(
    sessionFile,
    jsonl(sessionHeader("replacement", cwd), creationCall(), creationResult())
  )
  assert.equal(await revalidateResumeCandidate(scope, prURL, candidate, cwd), null)

  await rm(sessionFile)
  assert.equal(await revalidateResumeCandidate(scope, prURL, candidate, cwd), null)
})

test("when ownership evidence disappears or a transfer is unreadable, revalidation refuses resume", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const sessionFile = path.join(bucket, filename("historical"))
  const header = jsonl(sessionHeader("historical", cwd))
  await writeFile(sessionFile, `${header}${jsonl(creationCall(), creationResult())}`)
  const [candidate] = await findResumeCandidates(scope, prURL, cwd)

  const opaque = transferNotice({
    kind: "departed",
    to: "x".repeat(600 * 1024),
  })
  // Act
  await appendFile(sessionFile, jsonl(opaque))
  // Assert
  assert.equal(await revalidateResumeCandidate(scope, prURL, candidate, cwd), null)
  assert.deepEqual(await findPRSessions(scope, prURL), [])

  await writeFile(sessionFile, header)
  assert.equal(await revalidateResumeCandidate(scope, prURL, candidate, cwd), null)
})

test("when a resume URL is provided, only a qualified GitHub PR is accepted", () => {
  // Arrange
  const inputs = [
    "https://github.com/Example/Project/pull/42",
    "https://github.com/Example/Project/pull/42/changes",
    "https://github.com/example/project/pull/42/changes/extra",
    "https://github.com/example/project/issues/42",
    "https://github.com/example/project/pull/42?x=y",
    "https://github.com@example.org/example/project/pull/42",
    "https://github.com/example/project/pull/18446744073709551616",
  ]

  // Act
  const normalized = inputs.map(normalizePRResumeURL)

  // Assert
  assert.deepEqual(normalized, [prURL, prURL, null, null, null, null, null])
})

test("when one saved title matches the exact PR and origin, preflight returns its UUID and local title unless ambiguous", async (t) => {
  // Arrange
  const { bucket, cwd, root, scope } = await createFixture(t)
  const unrelatedCwd = path.join(root, "unrelated", "project")
  await mkdir(unrelatedCwd, { recursive: true })
  for (const [checkout, remote] of [
    [cwd, "git@github.com:example/project.git"],
    [unrelatedCwd, "https://github.com/unrelated/project.git"],
  ]) {
    execFileSync("git", ["init", "--quiet", checkout])
    execFileSync("git", ["-C", checkout, "config", "remote.origin.url", remote])
  }
  await writeFile(
    path.join(bucket, filename(otherID)),
    titledJournal(
      "PR#42: Same number from a different repository",
      sessionHeader(otherID, unrelatedCwd)
    )
  )
  await writeFile(
    path.join(bucket, filename("0197f412-3c4d-7123-8f90-1234567890ad")),
    titledJournal(
      "PR#420: Similar number",
      sessionHeader("0197f412-3c4d-7123-8f90-1234567890ad", cwd)
    )
  )
  await writeFile(
    path.join(bucket, filename("0197f412-3c4d-7123-8f90-1234567890ae")),
    titledJournal(
      "Investigate PR#42: Mere title mention",
      sessionHeader("0197f412-3c4d-7123-8f90-1234567890ae", cwd),
      userMessage(`Can you find the conversation for ${prURL}?`)
    )
  )
  const markedTitle = "PR#42: Fix workflow error pages — wrap"
  await writeFile(
    path.join(bucket, filename(matchingID)),
    titledJournal(markedTitle, sessionHeader(matchingID, cwd))
  )

  // Act
  const preflight = spawnSync(process.execPath, [titleFinder, scope.agentDir, scope.id, prURL], {
    encoding: "utf8",
  })

  const copyBucket = path.join(path.dirname(bucket), "-project-copy")
  await mkdir(copyBucket, { mode: 0o700 })
  const copyJournal = path.join(copyBucket, filename(matchingID))
  await writeFile(copyJournal, jsonl(sessionHeader(matchingID, unrelatedCwd)))
  const copiedSessionMatch = await findPRSessionByTitle(scope, prURL)
  await rm(copyJournal)

  const duplicateID = "0197f412-3c4d-7123-8f90-1234567890af"
  const duplicateTitle = "PR#42: Fix access after step deletion — wrap"
  await writeFile(
    path.join(bucket, filename(duplicateID)),
    titledJournal(
      duplicateTitle,
      sessionHeader(duplicateID, cwd),
      userMessage("Fix the access check after step deletion."),
      assistantStatus("Changed the access check to resolve the active workflow."),
      userMessage("Switch to PR #99 and fix a different regression."),
      assistantStatus("Fixed a different regression.")
    )
  )

  const ambiguousTitleMatch = await findPRSessionByTitle(scope, prURL)
  const candidates = await findPRSessions(scope, prURL)

  // Assert
  assert.equal(preflight.status, 0, preflight.stderr)
  assert.deepEqual(JSON.parse(preflight.stdout), { sessionId: matchingID, title: markedTitle })
  assert.equal(ambiguousTitleMatch, null)
  assert.equal(copiedSessionMatch, null)
  assert.deepEqual(
    new Map(
      candidates
        .filter(({ titleMatchesPR }) => titleMatchesPR)
        .map(({ sessionId, title }) => [sessionId, title])
    ),
    new Map([
      [matchingID, markedTitle],
      [duplicateID, duplicateTitle],
    ])
  )
  assert.deepEqual(candidates.find(({ sessionId }) => sessionId === duplicateID).excerpts, [
    { text: "User: Fix the access check after step deletion.", timestamp },
    { text: "Assistant: Changed the access check to resolve the active workflow.", timestamp },
  ])
})

test("when the selected session is untitled, lookup returns its exact ID and a null title", async (t) => {
  // Arrange
  const { bucket, cwd, root, scope } = await createFixture(t)
  const resultFile = path.join(root, "result")
  const tools = configureLookup(t, scope.agentDir, resultFile)
  let resultAtShutdown
  const ctx = lookupContext(() => {
    resultAtShutdown = readFile(resultFile, "utf8")
  })
  await writeFile(
    path.join(bucket, filename(matchingID)),
    jsonl(
      sessionHeader(matchingID, cwd),
      userMessage(`Please fix the expiry race on ${prURL}.`),
      assistantStatus("Fixed the expiry race in the retry path.")
    )
  )
  const otherProfile = path.join(root, "unselected")
  const otherBucket = path.join(otherProfile, "sessions", "-project")
  await mkdir(otherBucket, { recursive: true, mode: 0o700 })
  await writeFile(
    path.join(otherBucket, filename(otherID)),
    jsonl(sessionHeader(otherID, cwd), creationCall(), creationResult())
  )

  // Act
  const { candidates } = await runLookupTool(tools, "search_pr_sessions", {}, ctx)
  const { excerpts } = await runLookupTool(
    tools,
    "inspect_pr_session",
    { sessionId: matchingID },
    ctx
  )

  // Assert
  assert.deepEqual(excerpts, [
    { text: `User: Please fix the expiry race on ${prURL}.`, timestamp },
    { text: "Assistant: Fixed the expiry race in the retry path.", timestamp },
  ])
  assert.deepEqual(
    candidates.map(({ sessionId }) => sessionId),
    [matchingID]
  )
  assert.equal(JSON.stringify(candidates).includes(bucket), false)

  // Act / Assert: Invalid choices do not create a result.
  for (const sessionId of [matchingID.slice(0, -1), `${matchingID}\n`, otherID]) {
    await assert.rejects(runLookupTool(tools, "resume_found_session", { sessionId }, ctx), /UUID/)
  }
  await assert.rejects(stat(resultFile), { code: "ENOENT" })

  const selection = await runLookupTool(
    tools,
    "resume_found_session",
    { sessionId: matchingID },
    ctx
  )

  assert.deepEqual(selection, { sessionId: matchingID, title: null })
  assert.deepEqual(JSON.parse(await resultAtShutdown), selection)
  assert.equal((await stat(resultFile)).mode & 0o777, 0o600)
  await assert.rejects(
    runLookupTool(tools, "resume_found_session", { sessionId: matchingID }, ctx),
    { code: "EEXIST" }
  )
  assert.deepEqual(JSON.parse(await readFile(resultFile, "utf8")), selection)
})

test("when several sessions match, lookup shows dated evidence and returns the chosen title", async (t) => {
  // Arrange
  const { bucket, cwd, root, scope } = await createFixture(t)
  const resultFile = path.join(root, "result")
  const tools = configureLookup(t, scope.agentDir, resultFile)
  const ctx = lookupContext(() => {})
  const title = "PR#42: Fix the expiry race"
  const implementationTime = "2026-11-26T12:00:00.123Z"
  const verificationTime = "2026-11-27T12:00:00.123Z"
  const implementationJournal = path.join(bucket, filename(matchingID))
  const verificationJournal = path.join(bucket, filename(otherID))
  const fixRequest = userMessage(`Please fix the expiry race on ${prURL}.`)
  fixRequest.timestamp = undefined
  const fixReport = assistantStatus("Fixed the expiry race in the retry path.")
  fixReport.timestamp = implementationTime
  const verificationRequest = userMessage(`Verify the fix on ${prURL}.`)
  verificationRequest.timestamp = "2026-11-31T12:00:00.123Z"
  const verificationReport = assistantStatus("Reran the regression test; no changes made.")
  verificationReport.timestamp = verificationTime
  const unrelatedLog = creationResult("Log only")
  unrelatedLog.timestamp = "2026-12-31T12:00:00.123Z"

  await writeFile(
    implementationJournal,
    titledJournal(title, sessionHeader(matchingID, cwd), fixRequest, fixReport)
  )
  await writeFile(
    verificationJournal,
    titledJournal(
      "PR#42: Verify the expiry race fix",
      sessionHeader(otherID, cwd),
      verificationRequest,
      verificationReport,
      unrelatedLog
    )
  )
  const fileTouch = new Date("2026-12-01T12:00:00.000Z")
  await utimes(implementationJournal, fileTouch, fileTouch)

  // Act
  const { candidates } = await runLookupTool(tools, "search_pr_sessions", {}, ctx)
  const implementation = await runLookupTool(
    tools,
    "inspect_pr_session",
    { sessionId: matchingID },
    ctx
  )
  const verification = await runLookupTool(tools, "inspect_pr_session", { sessionId: otherID }, ctx)
  const selection = await runLookupTool(
    tools,
    "resume_found_session",
    { sessionId: matchingID },
    ctx
  )

  // Assert
  assert.deepEqual(
    new Map(candidates.map(({ sessionId, preview }) => [sessionId, preview])),
    new Map([
      [matchingID, { text: `User: Please fix the expiry race on ${prURL}.`, timestamp: null }],
      [otherID, { text: `User: Verify the fix on ${prURL}.`, timestamp: null }],
    ])
  )
  assert.deepEqual(implementation.excerpts, [
    { text: `User: Please fix the expiry race on ${prURL}.`, timestamp: null },
    { text: "Assistant: Fixed the expiry race in the retry path.", timestamp: implementationTime },
  ])
  assert.deepEqual(verification.excerpts, [
    { text: `User: Verify the fix on ${prURL}.`, timestamp: null },
    { text: "Assistant: Reran the regression test; no changes made.", timestamp: verificationTime },
  ])
  assert.ok(
    !JSON.stringify({ candidates, implementation, verification }).includes(fileTouch.toISOString())
  )
  assert.deepEqual(selection, { sessionId: matchingID, title })
  assert.deepEqual(JSON.parse(await readFile(resultFile, "utf8")), selection)
})

test("when a saved candidate disappears after lookup, the tool refuses handoff and leaves the terminal open", async (t) => {
  // Arrange
  const { bucket, cwd, root, scope } = await createFixture(t)
  const resultFile = path.join(root, "result")
  const sessionFile = path.join(bucket, filename(matchingID))
  const tools = configureLookup(t, scope.agentDir, resultFile)
  let shutdowns = 0
  const ctx = lookupContext(() => {
    shutdowns++
  })
  await writeFile(
    sessionFile,
    jsonl(sessionHeader(matchingID, cwd), creationCall(), creationResult())
  )

  // Act
  await runLookupTool(tools, "search_pr_sessions", {}, ctx)
  await rm(sessionFile)

  // Assert
  await assert.rejects(
    runLookupTool(tools, "resume_found_session", { sessionId: matchingID }, ctx),
    /does not identify one saved candidate/
  )
  await assert.rejects(stat(resultFile), { code: "ENOENT" })
  assert.equal(shutdowns, 0)
})

test("when the lookup tools are called from a persisted conversation, they refuse to search", async (t) => {
  // Arrange
  const { cwd, root, scope } = await createFixture(t)
  const resultFile = path.join(root, "result")
  const tools = configureLookup(t, scope.agentDir, resultFile)
  const ctx = {
    ...lookupContext(),
    sessionManager: { getSessionFile: () => path.join(cwd, "active-session.jsonl") },
  }

  // Act / Assert
  await assert.rejects(
    runLookupTool(tools, "search_pr_sessions", {}, ctx),
    /temporary main OMP terminal/
  )
})

function titledJournal(title, ...records) {
  const titleRecord = JSON.stringify({ type: "title", v: 1, title })
  return `${titleRecord}${" ".repeat(255 - Buffer.byteLength(titleRecord))}\n${jsonl(...records)}`
}

function configureLookup(t, agentDir, resultFile) {
  const settings = {
    OMPI_PR_RESUME_PROFILE_DIR: agentDir,
    OMPI_PR_RESUME_RESULT: resultFile,
    OMPI_PR_RESUME_URL: prURL,
  }
  const previous = Object.entries(settings).map(([key]) => [key, process.env[key]])
  Object.assign(process.env, settings)
  t.after(() => {
    for (const [key, value] of previous) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
  })
  const tools = new Map()
  registerPRResumePrompt({
    registerTool: (tool) => tools.set(tool.name, tool),
    zod: {
      object: () => ({ strict: () => ({}) }),
      string: () => ({}),
    },
  })
  return tools
}

function lookupContext(shutdown) {
  return {
    agent: { kind: "main" },
    mode: "tui",
    sessionManager: { getSessionFile: () => undefined },
    shutdown,
  }
}

async function runLookupTool(tools, name, params, ctx) {
  const { details } = await tools.get(name).execute("lookup", params, undefined, undefined, ctx)
  return details
}
