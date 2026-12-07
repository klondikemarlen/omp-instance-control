import { execFile } from "node:child_process"
import { constants } from "node:fs"
import { open, opendir } from "node:fs/promises"
import path from "node:path"
import { promisify } from "node:util"

const PR_URL =
  /^https:\/\/github\.com\/([a-zA-Z0-9](?:[a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?)\/([a-zA-Z0-9._-]{1,100})\/pull\/([1-9][0-9]{0,19})(?:\/changes)?$/
const SESSION_FILE = /^\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-\d{3}Z_([a-zA-Z0-9_-]{1,128})\.jsonl$/
// OMP stores main sessions one level below sessions/, in encoded cwd buckets.
const SESSION_BUCKET = /^(?:-.*|(?:home|tmp|abs)-.+-[a-f0-9]{64})$/
const DIRECTORY_FLAGS = constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_DIRECTORY
const TRANSCRIPT_FLAGS = constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK
const GROUP_OR_WORLD_WRITE = 0o022
const WORLD_WRITE = 0o002
const UNAVAILABLE_PATH = new Set(["EACCES", "ENOENT", "ENOTDIR", "ELOOP", "EPERM", "ESTALE"])
const HEADER_BYTES = 64 * 1024
const INITIAL_READ_BYTES = 4 * 1024
const RECORD_BYTES = 512 * 1024
const TRANSFER_MARKER = Buffer.from('"session-transfer"')
const ASSISTANT_ROLE = Buffer.from('"assistant"')
const USER_ROLE = Buffer.from('"user"')
const GITHUB_CLI = Buffer.from("gh")
const OPAQUE_TRANSFER = Symbol("oversized transfer record")
const TITLE_SLOT_BYTES = 256
const CREATE_EVIDENCE = "Created this pull request"
const SNIPPET_CHARACTERS = 560
const REFERENCE_WINDOWS = 4
const GITHUB_REFERENCE =
  /https:\/\/github\.com\/([\w-]+\/[\w.-]+)\/(?:pull|issues)\/([1-9]\d*)(?![\w-])/gi
const QUALIFIED_REFERENCE = /(?<![\w./-])([\w-]+\/[\w.-]+)#([1-9]\d*)(?![\w-])/gi
const SCOPED_REFERENCE = /(?:#|\b(?:issue|pr|pull request)[ #/_-]+)([1-9]\d*)(?![\w-])/gi
const NATIVE_SESSION_ID = /^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,127}$/
const SAVED_UUID = /^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/
const GITHUB_ORIGIN =
  /^(?:https:\/\/github\.com\/|ssh:\/\/git@github\.com\/|git@github\.com:)([\w-]+\/[\w.-]+)$/i
const runGit = promisify(execFile)

export async function findResumeCandidates(scope, url, cwd = process.cwd()) {
  const lookup = createLookup(scope, url)
  if (!lookup || !isAbsolutePath(cwd)) return []

  return findSavedSessions({ ...lookup, cwd })
}

export async function findPRSessions(scope, url) {
  const lookup = createLookup(scope, url)
  if (!lookup) {
    throw new Error("Expected an OMP profile and a qualified GitHub pull request URL.")
  }

  return findSavedSessions({ ...lookup, headless: true, repositoriesByCwd: new Map() })
}

export async function findPRSessionByTitle(scope, url) {
  const lookup = createLookup(scope, url)
  if (!lookup) return null

  const candidates = await findSavedSessions({
    ...lookup,
    headless: true,
    titleOnly: true,
    repositoriesByCwd: new Map(),
  })
  if (candidates.length !== 1) return null

  const [{ sessionId, title }] = candidates
  return { sessionId, title }
}

export function isSavedSessionUUID(value) {
  return typeof value === "string" && value.length === 36 && SAVED_UUID.test(value)
}

async function findSavedSessions(lookup) {
  const candidates = await withSessionsDirectory(lookup, async (sessions, forbiddenWriteBits) => {
    const matches = []
    const seenIDs = new Set()
    const repeatedIDs = new Set()
    for await (const bucket of directoryEntries(sessions)) {
      if (!bucket.isDirectory() || !isSessionBucket(bucket.name)) {
        continue
      }

      await withBucket(sessions, bucket.name, forbiddenWriteBits, async (directory) => {
        for await (const file of directoryEntries(directory)) {
          if (!file.isFile()) {
            continue
          }
          if (lookup.headless) {
            const sessionId = SESSION_FILE.exec(file.name)?.[1]
            if (isSavedSessionUUID(sessionId)) {
              if (seenIDs.has(sessionId)) repeatedIDs.add(sessionId)
              else seenIDs.add(sessionId)
            }
          }

          const candidate = await inspectTranscript(
            lookup,
            directory,
            bucket.name,
            file.name,
            forbiddenWriteBits
          )
          if (candidate) matches.push(candidate)
        }
      })
    }
    if (repeatedIDs.size === 0) return matches

    // Native resume must not pick a different journal with the same ID.
    return matches.filter(({ sessionId }) => !repeatedIDs.has(sessionId))
  })
  if (lookup.headless && candidates === null) {
    throw new Error("Cannot access a safe session archive in the selected profile.")
  }

  return (candidates ?? []).sort((left, right) => {
    if (lookup.headless) return left.sessionFile.localeCompare(right.sessionFile)

    return (
      right.updatedAt.localeCompare(left.updatedAt) ||
      left.sessionFile.localeCompare(right.sessionFile)
    )
  })
}

export async function revalidateResumeCandidate(scope, url, candidate, cwd) {
  const lookup = createLookup(scope, url)
  if (!lookup || !isAbsolutePath(cwd) || !isAbsolutePath(candidate?.sessionFile)) {
    return null
  }

  const [bucket, file, extra] = path
    .relative(lookup.sessionsRoot, candidate.sessionFile)
    .split(path.sep)
  if (!isSessionBucket(bucket) || !SESSION_FILE.test(file) || extra !== undefined) {
    return null
  }

  const refreshed = await withSessionsDirectory(lookup, (sessions, forbiddenWriteBits) =>
    withBucket(sessions, bucket, forbiddenWriteBits, (directory) =>
      inspectTranscript({ ...lookup, cwd }, directory, bucket, file, forbiddenWriteBits)
    )
  )
  if (
    refreshed?.sessionId === candidate.sessionId &&
    refreshed.cwd === candidate.cwd &&
    refreshed.evidence === candidate.evidence
  ) {
    return refreshed
  }
  return null
}

function createLookup(scope, url) {
  const canonicalURL = normalizePRResumeURL(url)
  if (
    !isAbsolutePath(scope?.agentDir) ||
    typeof scope.id !== "string" ||
    scope.id.length !== 16 ||
    !/^[a-f0-9]+$/.test(scope.id) ||
    !canonicalURL
  ) {
    return null
  }

  const [, owner, repo, number] = PR_URL.exec(canonicalURL)
  return {
    sessionsRoot: path.join(scope.agentDir, "sessions"),
    url: canonicalURL,
    repository: `${owner}/${repo}`,
    number,
  }
}

function isAbsolutePath(value) {
  return isSafePathText(value) && path.isAbsolute(value) && path.resolve(value) === value
}

function isSafePathText(value) {
  return (
    typeof value === "string" && value.length <= 4096 && !/\p{Cc}|\p{Bidi_Control}/u.test(value)
  )
}

function isSessionBucket(name) {
  return isSafePathText(name) && SESSION_BUCKET.test(name)
}

export function normalizePRResumeURL(value) {
  const match = typeof value === "string" && PR_URL.exec(value)
  if (
    !match ||
    match[0] !== value ||
    match[2] === "." ||
    match[2] === ".." ||
    BigInt(match[3]) > 2n ** 64n - 1n
  ) {
    return null
  }
  return `https://github.com/${match[1].toLowerCase()}/${match[2].toLowerCase()}/pull/${match[3]}`
}

// Resolve each path segment relative to an open directory, never following a
// symlink even if a bucket is replaced between enumeration and open.
function descriptorPath(directory, name = "") {
  return `/proc/self/fd/${directory.fd}/${name}`
}

async function withSessionsDirectory({ sessionsRoot, headless }, visit) {
  const agentDir = path.dirname(sessionsRoot)
  const components = sessionsRoot.slice(1).split(path.sep)
  const uid = process.getuid()
  let forbiddenWriteBits = GROUP_OR_WORLD_WRITE
  let directory
  try {
    directory = await open("/", DIRECTORY_FLAGS)
    let current = ""
    for (const name of components) {
      current += `/${name}`
      const parent = directory
      directory = await open(descriptorPath(parent, name), DIRECTORY_FLAGS)
      await parent.close()
      const info = await directory.stat()
      const stickyTmp = current === "/tmp" && info.uid === 0 && (info.mode & 0o1000) !== 0
      const owned = info.uid === uid
      const writableByOthers = (info.mode & forbiddenWriteBits) !== 0
      if ((!owned && info.uid !== 0) || (writableByOthers && !stickyTmp)) {
        return null
      }

      if ((current === sessionsRoot || current === agentDir) && !owned) {
        return null
      }

      // A private agent directory prevents other group members from reaching
      // OMP's group-writable journals. Apply this only to headless discovery.
      if (current === agentDir && headless && (info.mode & 0o777) === 0o700) {
        forbiddenWriteBits = WORLD_WRITE
      }
    }
    return await visit(directory, forbiddenWriteBits)
  } catch (error) {
    return unavailablePath(error)
  } finally {
    await directory?.close()
  }
}

async function withBucket(parent, name, forbiddenWriteBits, visit) {
  let directory
  try {
    directory = await open(descriptorPath(parent, name), DIRECTORY_FLAGS)
    const info = await directory.stat()
    if (info.uid !== process.getuid() || (info.mode & forbiddenWriteBits) !== 0) {
      return null
    }

    return await visit(directory)
  } catch (error) {
    return unavailablePath(error)
  } finally {
    await directory?.close()
  }
}

async function* directoryEntries(directory) {
  const entries = await opendir(descriptorPath(directory))
  yield* entries
}

function unavailablePath(error) {
  if (UNAVAILABLE_PATH.has(error.code)) {
    return null
  }

  throw new Error("Could not read saved OMP sessions in this profile.", { cause: error })
}

async function inspectTranscript(lookup, directory, bucket, name, forbiddenWriteBits) {
  const match = SESSION_FILE.exec(name)
  if (!match || match[0] !== name) return null

  const sessionId = match[1]
  if (lookup.headless && !NATIVE_SESSION_ID.test(sessionId)) return null
  if (lookup.titleOnly && !isSavedSessionUUID(sessionId)) return null

  const sessionFile = path.join(lookup.sessionsRoot, bucket, name)
  let transcript
  try {
    transcript = await open(descriptorPath(directory, name), TRANSCRIPT_FLAGS)
    const info = await transcript.stat()
    const hasOwnerAccess = (info.mode & 0o600) === 0o600
    const writableByOthers = (info.mode & forbiddenWriteBits) !== 0
    if (
      !info.isFile() ||
      info.uid !== process.getuid() ||
      info.nlink !== 1 ||
      !hasOwnerAccess ||
      writableByOthers
    ) {
      return null
    }

    const lines = readLines(transcript, info.size)
    let { value: headerLine } = await lines.next()
    let header = parseRecord(headerLine)
    let title
    if (headerLine?.length === TITLE_SLOT_BYTES - 1 && header?.type === "title" && header.v === 1) {
      if (
        lookup.headless &&
        typeof header.title === "string" &&
        !/[\p{Cc}\p{Bidi_Control}]/u.test(header.title)
      ) {
        title = header.title
      }
      const next = await lines.next(true)
      headerLine = next.value
      header = parseRecord(headerLine)
    }
    if (!headerLine || headerLine.length >= HEADER_BYTES || !isSessionHeader(header, sessionId)) {
      return null
    }

    if (
      (lookup.cwd !== undefined && header.cwd !== lookup.cwd) ||
      (!lookup.headless && (header.parentSession || header.continuationOf))
    ) {
      return null
    }

    const titleMatchesPR =
      title?.startsWith(`PR#${lookup.number}:`) && (await hasTargetRepository(lookup, header.cwd))
    if (lookup.titleOnly && !titleMatchesPR) return null

    const matchEvidence = await findEvidence(lines, lookup, header, titleMatchesPR)
    if (!matchEvidence) {
      return null
    }

    const after = await transcript.stat()
    if (
      after.ctimeMs !== info.ctimeMs ||
      after.mtimeMs !== info.mtimeMs ||
      after.size !== info.size
    ) {
      return null
    }
    return {
      sessionId,
      sessionFile,
      cwd: header.cwd,
      ...matchEvidence,
      ...(title !== undefined && { title }),
      ...(titleMatchesPR && { titleMatchesPR }),
      updatedAt: info.mtime.toISOString(),
    }
  } catch (error) {
    return unavailablePath(error)
  } finally {
    await transcript?.close()
  }
}

async function hasTargetRepository({ repositoriesByCwd, repository }, cwd) {
  if (!repositoriesByCwd.has(cwd)) {
    repositoriesByCwd.set(cwd, await readGitHubOrigin(cwd))
  }
  return repositoriesByCwd.get(cwd) === repository
}

async function readGitHubOrigin(cwd) {
  // Inherited Git overrides must not redirect lookup to the invoking checkout.
  const env = Object.fromEntries(
    Object.entries(process.env).filter(([name]) => !name.startsWith("GIT_"))
  )
  try {
    const { stdout } = await runGit(
      "git",
      ["config", "--local", "--get-all", "remote.origin.url"],
      {
        cwd,
        env,
        timeout: 1000,
        maxBuffer: 4096,
      }
    )
    const match = GITHUB_ORIGIN.exec(stdout.trimEnd())
    return match?.[1].replace(/\.git$/i, "").toLowerCase()
  } catch {
    // A missing checkout or unreadable origin does not corroborate the title.
    return null
  }
}

function isSessionHeader(header, sessionId) {
  return (
    header?.type === "session" &&
    header.id === sessionId &&
    isAbsolutePath(header.cwd) &&
    header.origin === undefined &&
    (header.version === undefined || [1, 2, 3].includes(header.version))
  )
}

function parseRecord(line) {
  if (!Buffer.isBuffer(line)) {
    return null
  }

  try {
    return JSON.parse(line.toString("utf8"))
  } catch {
    return null
  }
}

// Avoid reading entire journals or retaining a huge JSONL record in memory.
async function* readLines(file, size) {
  const chunk = Buffer.allocUnsafe(HEADER_BYTES)
  const overlapBytes = TRANSFER_MARKER.length - 1
  let record
  let carried = 0
  let oversized = false
  // The caller requests one more bounded header record after a title slot.
  let readingHeader = true
  for (let position = 0; position < size;) {
    const { bytesRead } = await file.read(
      chunk,
      0,
      Math.min(position === 0 ? INITIAL_READ_BYTES : chunk.length, size - position),
      position
    )
    if (bytesRead === 0) return
    position += bytesRead

    const bytes = chunk.subarray(0, bytesRead)
    for (let start = 0; start < bytesRead;) {
      const newline = bytes.indexOf(0x0a, start)
      const end = newline < 0 ? bytesRead : newline
      const segment = bytes.subarray(start, end)
      if (readingHeader && carried + segment.length >= HEADER_BYTES) return

      if (oversized || carried + segment.length > RECORD_BYTES) {
        // An oversized message can be skipped, but not a possible transfer.
        const prefix = record.subarray(0, carried)
        const overlap = Buffer.concat([
          prefix.subarray(-overlapBytes),
          segment.subarray(0, overlapBytes),
        ])
        if (
          (!oversized && prefix.includes(TRANSFER_MARKER)) ||
          overlap.includes(TRANSFER_MARKER) ||
          segment.includes(TRANSFER_MARKER)
        ) {
          yield OPAQUE_TRANSFER
          return
        }
        const tail = segment.length >= overlapBytes ? segment : overlap
        carried = tail.subarray(-overlapBytes).copy(record)
        oversized = true
      } else if (carried > 0 || newline < 0) {
        record ??= Buffer.allocUnsafe(RECORD_BYTES)
        carried += segment.copy(record, carried)
      }

      if (newline >= 0) {
        const line = oversized ? null : carried > 0 ? record.subarray(0, carried) : segment
        readingHeader = (yield line) === true
        carried = 0
        oversized = false
      }
      start = end + 1
    }
  }
  if (carried > 0 && !oversized) yield record.subarray(0, carried)
}

async function findEvidence(lines, lookup, header, titleMatchesPR) {
  const { url, headless, titleOnly } = lookup
  const conversation =
    headless && !titleOnly ? collectConversationEvidence(lookup, header.cwd, titleMatchesPR) : null
  const isLegacy = header.version === undefined || header.version === 1
  let evidence = null
  let creationTimestamp
  let latestTransfer
  const calls = new Set()
  let assistantEntryId
  let lastResultEntryId

  for await (const line of lines) {
    if (line === OPAQUE_TRANSFER) {
      return null
    }

    const mayBeTransfer = line?.includes(TRANSFER_MARKER)
    if (titleOnly && !mayBeTransfer) continue
    if (!mayBeTransfer) {
      if (!conversation && evidence === CREATE_EVIDENCE) continue

      const mayBeConversation =
        conversation && (line?.includes(USER_ROLE) || line?.includes(ASSISTANT_ROLE))
      if (
        calls.size === 0 &&
        !mayBeConversation &&
        (!line?.includes(ASSISTANT_ROLE) || !line.includes(GITHUB_CLI))
      ) {
        continue
      }
    }
    const entry = parseRecord(line)
    if (!entry) {
      if (mayBeTransfer) {
        return null
      }

      calls.clear()
      continue
    }
    if (mayBeTransfer) {
      const transfer = transferKind(entry)
      if (transfer === "invalid") {
        return null
      }

      if (transfer) latestTransfer = transfer
    }
    if (titleOnly) continue
    if (entry.type !== "message") {
      continue
    }

    const message = entry.message
    if (message?.role === "user" || message?.role === "assistant") {
      conversation?.observe(entry)
    }
    if (evidence === CREATE_EVIDENCE) continue

    if (message?.role === "assistant") {
      calls.clear()
      assistantEntryId = entry.id
      lastResultEntryId = undefined
      if (typeof assistantEntryId !== "string" && !isLegacy) {
        continue
      }

      if (!Array.isArray(message.content) || ["aborted", "error"].includes(message.stopReason)) {
        continue
      }

      for (const block of message.content) {
        if (
          block?.type === "toolCall" &&
          block.name === "bash" &&
          typeof block.id === "string" &&
          block.id.length > 0 &&
          !block.arguments?.async &&
          !block.arguments?.notify &&
          !block.arguments?.name &&
          isDirectPRCreate(block.arguments?.command)
        ) {
          calls.add(block.id)
        }
      }
    } else if (message?.role === "toolResult") {
      // Version 1 journals lacked entry IDs and are ordered by their records.
      if (
        entry.parentId !== assistantEntryId &&
        (lastResultEntryId === undefined || entry.parentId !== lastResultEntryId)
      ) {
        calls.clear()
        continue
      }
      lastResultEntryId = entry.id
      if (calls.delete(message.toolCallId) && hasSuccessfulPROutput(message, url)) {
        evidence = CREATE_EVIDENCE
        if (conversation) creationTimestamp = entry.timestamp
      }
    } else {
      calls.clear()
    }
  }
  if (latestTransfer === "departed" || latestTransfer === "forked") return null
  if (titleOnly) return {}
  if (!conversation) return evidence ? { evidence } : null

  const excerpts = conversation.finish()
  if (evidence === CREATE_EVIDENCE) {
    const timestamp = journalTimestamp(creationTimestamp)
    excerpts.push({
      text: `Journal: a successful gh pr create result returned ${url}.`,
      timestamp,
    })
  } else if (excerpts.length && conversation.inTargetWorktree) {
    excerpts.unshift({
      text: `Journal: checkout path identifies worktree #${lookup.number} in ${lookup.repository}.`,
      timestamp: null,
    })
  }
  return excerpts.length || titleMatchesPR ? { excerpts } : null
}

function collectConversationEvidence({ repository, number }, cwd, titleMatchesPR) {
  const escapedRepo = repository.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")
  const hasRepositoryCwd =
    titleMatchesPR || new RegExp(`/${escapedRepo}(?:-worktrees/|/|$)`, "i").test(cwd)
  const worktreeReference = new RegExp(
    `(?<![\\w.-])${escapedRepo}-worktrees/(?:issue[-_]|pr[-_])?${number}(?![\\w])`,
    "i"
  )
  const inTargetWorktree = worktreeReference.test(cwd)
  const windows = []
  let previous
  let pendingWindow
  let conflictingTurn = false

  const findReference = (text) =>
    referenceOffset(text, repository, number, worktreeReference, hasRepositoryCwd)

  return {
    inTargetWorktree,
    observe({ message, timestamp }) {
      if (message.role === "assistant" && ["aborted", "error"].includes(message.stopReason)) return

      const isUserTurn = message.role === "user"
      if (isUserTurn) {
        previous = undefined
        pendingWindow = undefined
        conflictingTurn = false
      }

      const current = conversationExcerpt(message, findReference)
      if (!current) return
      if (current.hasConflictingReference) {
        conflictingTurn = true
        previous = undefined
        pendingWindow = undefined
        return
      }
      if (current.hasReference) conflictingTurn = false
      if (conflictingTurn) return

      const excerpt = { text: current.snippet, timestamp }
      if (pendingWindow) {
        pendingWindow.after = excerpt
        pendingWindow = undefined
      }

      if (current.hasReference || inTargetWorktree || titleMatchesPR) {
        // Keep the first anchor and the most recent windows, not every repeat.
        if (windows.length === REFERENCE_WINDOWS) windows.splice(1, 1)
        pendingWindow = { before: previous, anchor: excerpt }
        windows.push(pendingWindow)
      }
      previous = excerpt
    },
    finish() {
      const excerpts = windows.flatMap(({ before, anchor, after }) => [before, anchor, after])
      return [...new Set(excerpts.filter(Boolean))].map((excerpt) => {
        const timestamp = journalTimestamp(excerpt.timestamp)
        return { text: excerpt.text, timestamp }
      })
    },
  }
}

function journalTimestamp(timestamp) {
  if (typeof timestamp !== "string" || timestamp.length !== 24) return null

  const date = new Date(timestamp)
  if (!Number.isFinite(date.getTime()) || date.toISOString() !== timestamp) return null

  return timestamp
}

function referenceOffset(text, repository, number, worktreeReference, hasRepositoryCwd) {
  let hasQualifiedReference = false
  for (const pattern of [GITHUB_REFERENCE, QUALIFIED_REFERENCE]) {
    for (const match of text.matchAll(pattern)) {
      if (match[1].toLowerCase() === repository && match[2] === number) return match.index
      hasQualifiedReference = true
    }
  }
  // An explicitly different repository or number takes precedence over a bare
  // reference interpreted from the session's checkout path.
  if (hasQualifiedReference) return null

  const worktree = worktreeReference.exec(text)
  if (worktree) return worktree.index

  if (!hasRepositoryCwd) return -1
  let hasOtherNumber = false
  for (const match of text.matchAll(SCOPED_REFERENCE)) {
    if (match[1] === number) return match.index
    hasOtherNumber = true
  }
  return hasOtherNumber ? null : -1
}

function conversationExcerpt(message, findReference) {
  let excerpt
  if (typeof message.content === "string") {
    excerpt = textExcerpt(message.role, message.content, findReference)
  } else if (Array.isArray(message.content)) {
    for (const block of message.content) {
      if (block?.type !== "text" || typeof block.text !== "string") continue

      const candidate = textExcerpt(message.role, block.text, findReference)
      if (candidate?.hasReference) return candidate
      if (!excerpt || candidate?.hasConflictingReference) excerpt = candidate
    }
  }
  return excerpt
}

function textExcerpt(role, text, findReference) {
  const reference = findReference(text)
  const prefix = role === "user" ? "User: " : "Assistant: "
  const start = Math.max(0, (reference ?? -1) - 160)
  const end = start + SNIPPET_CHARACTERS - prefix.length - 2
  const excerpt = text.slice(start, end).trim()
  if (!excerpt) return

  const snippet = `${prefix}${start ? "…" : ""}${excerpt}${end < text.length ? "…" : ""}`
  return {
    hasReference: reference !== null && reference >= 0,
    hasConflictingReference: reference === null,
    snippet,
  }
}

// Mirror the structured markers in OMP's session/session-transfer.ts. A stale
// source can cause switchSession to fork, which is not a successful resume.
function transferKind(entry) {
  if (entry.type !== "custom_message" || entry.customType !== "session-transfer") return

  const { details } = entry
  if (
    details?.kind === "arrived" &&
    typeof details.fromCwd === "string" &&
    typeof details.cwd === "string"
  ) {
    return "arrived"
  }
  if (details?.kind === "departed" && typeof details.to === "string") {
    return "departed"
  }

  if (
    details?.kind === "forked" &&
    typeof details.source === "string" &&
    typeof details.to === "string"
  ) {
    return "forked"
  }
  return "invalid"
}

function hasSuccessfulPROutput(message, url) {
  if (message.toolName !== "bash" || message.isError !== false || !Array.isArray(message.content)) {
    return false
  }

  const { details, content } = message
  if (
    (details?.exitCode !== undefined && details.exitCode !== 0) ||
    details?.timedOut ||
    details?.async
  ) {
    return false
  }
  if (content.length !== 1 || content[0]?.type !== "text" || typeof content[0].text !== "string") {
    return false
  }

  // gh prints the created URL to stdout. The Bash tool merges output, so only
  // admit known diagnostics around that single URL, not arbitrary other text.
  const lines = content[0].text.split(/\r?\n/).filter((line) => line.trim() !== "")
  if (details?.wallTimeNoticeEmitted === true && Number.isFinite(details.wallTimeMs)) {
    const notice = `Wall time: ${(details.wallTimeMs / 1000).toFixed(2)} seconds`
    if (lines.at(-1) === notice) lines.pop()
  }
  if (/^Warning: \d+ uncommitted changes?$/.test(lines[0])) lines.shift()
  const banner = lines[0]?.match(
    /^Creating (?:draft )?pull request for [\w./:-]+ into [\w./-]+ in ([\w.-]+\/[\w.-]+)$/
  )
  if (banner && url.startsWith(`https://github.com/${banner[1].toLowerCase()}/pull/`)) {
    lines.shift()
  }
  return lines.length === 1 && normalizePRResumeURL(lines[0]) === url
}

// Recognize one literal command, not shell syntax capable of printing another
// command's URL or masking a failed create. Nothing here is executed.
function isDirectPRCreate(command) {
  if (typeof command !== "string" || !/^[ \t]*gh[ \t]+pr[ \t]+create(?:[ \t]|$)/.test(command)) {
    return false
  }
  let quote = ""
  let word = ""
  for (let index = 0; index < command.length; index++) {
    const character = command[index]
    if (character === quote) {
      quote = ""
    } else if (quote === "'") {
      word += character
    } else if (character === "\\") {
      const next = command[++index]
      if (next === undefined || (quote === '"' && !'\\$`"\n'.includes(next))) {
        return false
      }

      if (next !== "\n") word += next
    } else if (quote === '"') {
      if (character === "$" || character === "`") {
        return false
      }

      word += character
    } else if (character === "'" || character === '"') {
      quote = character
    } else if (character === " " || character === "\t") {
      if (isNonCreatingFlag(word)) {
        return false
      }

      word = ""
    } else {
      if ("\n\r;&|<>()$`#*?[]{}~".includes(character)) {
        return false
      }

      word += character
    }
  }
  return quote === "" && !isNonCreatingFlag(word)
}

function isNonCreatingFlag(word) {
  return /^(?:--(?:help|web|dry-run)(?:=|$)|-[^-]*[hw])/.test(word)
}
