import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import {
  appendFile,
  chmod,
  link,
  mkdir,
  mkdtemp,
  rm,
  symlink,
  utimes,
  writeFile as writeJournalFile,
} from "node:fs/promises"
import { tmpdir } from "node:os"
import path from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"

import {
  findPRSessions,
  findResumeCandidates,
  normalizePRResumeURL,
  revalidateResumeCandidate,
} from "../../linux/pr-resume.js"
import { getScope } from "../../protocol/index.js"

const prURL = "https://github.com/example/project/pull/42"
const timestamp = "2026-11-25T00:00:00.000Z"
const filename = (id) => `2026-11-25T00-00-00-000Z_${id}.jsonl`
const finder = fileURLToPath(new URL("../../linux/find-pr-sessions.js", import.meta.url))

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

test("when sibling worktrees contain PR work, shell lookup returns session identities without journal content", async (t) => {
  // Arrange
  const { bucket, cwd, root, scope } = await createFixture(t)
  const worktreeBucket = path.join(path.dirname(bucket), "-project-worktrees-fix")
  const worktreeCwd = path.join(root, "project-worktrees", "fix")
  await mkdir(worktreeBucket, { mode: 0o700 })
  await mkdir(worktreeCwd, { recursive: true })

  const relatedID = "0197f412-3c4d-7123-8f90-1234567890ab"
  const relatedJournal = path.join(worktreeBucket, filename(relatedID))
  const createdJournal = path.join(bucket, filename("creator"))
  const push = assistantStatus(
    `Pushed \`abc1234567\` to [PR #42](${prURL}/files). Private status detail.`
  )
  await writeFile(relatedJournal, jsonl(sessionHeader(relatedID, worktreeCwd), push))
  await writeFile(
    createdJournal,
    jsonl(sessionHeader("creator", cwd), push, creationCall(), creationResult())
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
  const result = spawnSync(process.execPath, [finder, scope.agentDir, scope.id, prURL], {
    cwd: root,
    encoding: "utf8",
  })
  const interactiveMatches = await findResumeCandidates(scope, prURL, cwd)

  // Assert
  assert.equal(result.status, 0, result.stderr)
  assert.deepEqual(JSON.parse(result.stdout), [
    {
      sessionId: relatedID,
      sessionFile: relatedJournal,
      cwd: worktreeCwd,
      evidence: "Session reported pushing changes to this pull request",
      updatedAt: relatedActivity.toISOString(),
    },
    {
      sessionId: "creator",
      sessionFile: createdJournal,
      cwd,
      evidence: "Created this pull request",
      updatedAt: createdActivity.toISOString(),
    },
  ])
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

test("when a PR is only mentioned or the push went elsewhere, shell lookup finds no match", async (t) => {
  // Arrange
  const { bucket, cwd, scope } = await createFixture(t)
  const push = `Pushed a commit to [PR #42](${prURL}).`
  const userClaim = assistantStatus(push)
  userClaim.message.role = "user"
  const lookupOnly = [
    [
      "lookup",
      creationCall("gh pr view --json url"),
      creationResult(),
      assistantStatus(`Found the session that pushed to [PR #42](${prURL}).`),
    ],
    ["nonmatching-id", assistantStatus(`Pushed the fix to ${prURL}0.`)],
    [
      "nonmatching-repository",
      assistantStatus(
        "Pushed a commit to [PR #42](https://github.com/example/project-copy/pull/42)."
      ),
    ],
    ["other-destination", assistantStatus(`Pushed the fix to main. See [PR #42](${prURL}).`)],
    ["planned-push", assistantStatus(`I will push the fix to [PR #42](${prURL}).`)],
    ["push-question", assistantStatus(`Pushed a commit to [PR #42](${prURL})?`)],
    ["quoted-push", assistantStatus(`> ${push}`)],
    ["fenced-push", assistantStatus(`Example:\n\`\`\`text\n${push}\n\`\`\``)],
    ["user-claim", userClaim],
  ]
  for (const [id, ...records] of lookupOnly) {
    await writeFile(path.join(bucket, filename(id)), jsonl(sessionHeader(id, cwd), ...records))
  }

  // Act
  const candidates = await findPRSessions(scope, prURL)

  // Assert
  assert.deepEqual(candidates, [])
})

test("when the scope ID is invalid, shell lookup fails without returning candidates", async (t) => {
  // Arrange
  const { agentDir, id } = (await createFixture(t)).scope

  // Act
  const result = spawnSync(process.execPath, [finder, agentDir, `${id}\n`, prURL], {
    encoding: "utf8",
  })

  // Assert
  assert.equal(result.status, 1)
  assert.equal(result.stdout, "")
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
  const fork = path.join(bucket, filename("fork"))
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
  const forkHeader = sessionHeader("fork", cwd, {
    parentSession: "original",
  })
  await writeFile(fork, jsonl(forkHeader, creationCall(), creationResult()))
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

  await writeFile(sessionFile, header)
  assert.equal(await revalidateResumeCandidate(scope, prURL, candidate, cwd), null)
})

test("when a resume URL is provided, only a qualified GitHub PR is accepted", () => {
  // Arrange
  const inputs = [
    "https://github.com/Example/Project/pull/42",
    "https://github.com/example/project/issues/42",
    "https://github.com/example/project/pull/42?x=y",
    "https://github.com@example.org/example/project/pull/42",
    "https://github.com/example/project/pull/18446744073709551616",
  ]

  // Act
  const normalized = inputs.map(normalizePRResumeURL)

  // Assert
  assert.deepEqual(normalized, [prURL, null, null, null, null])
})
