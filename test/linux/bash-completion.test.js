import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { existsSync, mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"

const completion = fileURLToPath(new URL("../../linux/bash-completion/ompi", import.meta.url))
const framework = "/usr/share/bash-completion/bash_completion"
const bashAvailable = process.platform === "linux" && existsSync(framework)
const defaultRestartId = "a1".repeat(16)
const workRestartId = "b2".repeat(16)
const workRunningId = `b2${"c3".repeat(15)}`
const defaultPendingWords = "forest-silver-ocean-stone-breeze"
const workPendingWords = "forest-silver-ember-stone-breeze"
const workMemberWords = "forest-silver-meadow-stone-breeze"

function complete(words, cwd) {
  const result = spawnSync(
    "bash",
    [
      "--noprofile",
      "--norc",
      "-c",
      [
        'source "$1"',
        'source "$2"',
        "shift 2",
        "exec 3>&2",
        "command() {",
        '  if [[ $1 != ompi ]]; then builtin command "$@"; return; fi',
        '  case "${*:2}" in',
        `    'control _restart-targets') printf '%s\\n' ${defaultRestartId} ;;`,
        `    'control _restart-targets --profile work') printf '%s\\n' ${workRestartId} ${workRunningId} ;;`,
        `    'control _restart-targets --running --profile work') printf '%s\\n' ${workRunningId} ;;`,
        "    'control _restart-targets --profile all') ;;",
        `    'control _group-complete --pending') printf '%s\\n' ${defaultPendingWords} ;;`,
        `    'control _group-complete --pending --profile work') printf '%s\\n' ${workPendingWords} ;;`,
        `    'control _group-complete --members --profile work') printf '%s\\n' ${workMemberWords} ;;`,
        '    *) printf "Unexpected completion query: %s\\n" "$*" >&3; return 1 ;;',
        "  esac",
        "}",
        'COMP_WORDS=("$@")',
        "COMP_CWORD=$(( $# - 1 ))",
        'COMP_LINE="${COMP_WORDS[*]}"',
        "COMP_POINT=${#COMP_LINE}",
        "_ompi",
        'printf "%s\\n" "${COMPREPLY[@]}"',
      ].join("\n"),
      "bash-completion-test",
      framework,
      completion,
      ...words,
    ],
    { cwd, encoding: "utf8" }
  )
  if (result.status !== 0 || result.stderr) {
    throw new Error(result.stderr || `Bash exited with ${result.status}`)
  }

  return result.stdout.trim().split("\n").filter(Boolean)
}

for (const { condition, words, expected } of [
  {
    condition: "a list query flag is requested",
    words: ["ompi", "control", "list", "--q"],
    expected: ["--query"],
  },
  {
    condition: "a list query expression has been supplied",
    words: ["ompi", "control", "list", "--query", "length(@)", "--"],
    expected: ["--profile", "--json"],
  },
  {
    condition: "the resume action is typed",
    words: ["ompi", "control", "resu"],
    expected: ["resume"],
  },
  {
    condition: "help is requested for resume",
    words: ["ompi", "control", "help", "resu"],
    expected: ["resume"],
  },
  {
    condition: "a PR URL is supplied",
    words: ["ompi", "control", "resume", "https://github.com/org/repo/pull/1", "--"],
    expected: ["--profile"],
  },
  {
    condition: "a native session ID prefix is supplied",
    words: ["ompi", "control", "resume", "019abcde", "--"],
    expected: ["--profile"],
  },
  {
    condition: "restart needs a target",
    words: ["ompi", "control", "restart", ""],
    expected: ["all", defaultRestartId],
  },
  {
    condition: "restart needs a target in a selected profile",
    words: ["ompi", "control", "restart", "--profile", "work", ""],
    expected: ["all", workRestartId, workRunningId],
  },
  {
    condition: "all restart targets are selected",
    words: ["ompi", "control", "restart", "all", ""],
    expected: ["now"],
  },
  {
    condition: "an instance prefix is followed by a partial now",
    words: ["ompi", "control", "restart", "a1", "n"],
    expected: ["now"],
  },
  {
    condition: "the trailing now is complete",
    words: ["ompi", "control", "restart", "all", "now", ""],
    expected: [],
  },
  {
    condition: "a JSON option has already been consumed",
    words: ["ompi", "control", "restart", "all", "--json=true", "--"],
    expected: ["--profile"],
  },
  {
    condition: "a profile value equals the all target word",
    words: ["ompi", "control", "restart", "--profile", "all", "a"],
    expected: ["all"],
  },
  {
    condition: "a profile value is pending",
    words: ["ompi", "control", "restart", "all", "--profile", "--j"],
    expected: [],
  },
  {
    condition: "a profile was supplied inline",
    words: ["ompi", "control", "restart", "all", "--profile=work", "--"],
    expected: ["--json"],
  },
  {
    condition: "the end-of-options delimiter is complete",
    words: ["ompi", "control", "restart", "all", "--", "--n"],
    expected: [],
  },
  {
    condition: "cleanup is selected",
    words: ["ompi", "control", "cleanup", "--n"],
    expected: [],
  },
  {
    condition: "the send verb offers options before the target",
    words: ["ompi", "control", "send", "--"],
    expected: ["--json", "--profile"],
  },
  {
    condition: "the steer verb offers options before the target",
    words: ["ompi", "control", "steer", "--"],
    expected: ["--json", "--profile"],
  },
  {
    condition: "a send target is needed in a selected profile",
    words: ["ompi", "control", "send", "--profile=work", "b2"],
    expected: [workRunningId],
  },
  {
    condition: "a steer target is needed in a selected profile",
    words: ["ompi", "control", "steer", "--profile", "work", "b2"],
    expected: [workRunningId],
  },
  {
    condition: "a steer target is complete and its message starts with an option",
    words: ["ompi", "control", "steer", "a".repeat(32), "--"],
    expected: [],
  },
  {
    condition: "a send target is complete and its message starts with an option",
    words: ["ompi", "control", "send", "a".repeat(32), "--"],
    expected: [],
  },
  {
    condition: "a send profile value is pending",
    words: ["ompi", "control", "send", "--profile", "--"],
    expected: [],
  },
  {
    condition: "the retired work command prefix is typed",
    words: ["ompi", "control", "wo"],
    expected: [],
  },
  {
    condition: "help is requested for the retired work command prefix",
    words: ["ompi", "control", "help", "wo"],
    expected: [],
  },
  {
    condition: "the retired work command is entered",
    words: ["ompi", "control", "work", ""],
    expected: [],
  },
  {
    condition: "a checkpoint operation is selected",
    words: ["ompi", "control", "restore", "checkpoint", "--"],
    expected: ["--profile"],
  },
  {
    condition: "recovery listing already consumes JSON",
    words: ["ompi", "control", "restore", "list", "--json", "--"],
    expected: ["--from", "--profile"],
  },
  {
    condition: "a recovery operation is complete",
    words: ["ompi", "control", "restore", "checkpoint", ""],
    expected: [],
  },
  {
    condition: "a pending join fingerprint is typed",
    words: ["ompi", "control", "join", "forest-"],
    expected: [defaultPendingWords],
  },
  {
    condition: "a pending join fingerprint is typed for another profile",
    words: ["ompi", "control", "join", "--profile=work", "forest-"],
    expected: [workPendingWords],
  },
  {
    condition: "an unknown join fingerprint is typed",
    words: ["ompi", "control", "join", "unrecognized-fingerprint"],
    expected: [],
  },
  {
    condition: "a revoke fingerprint is typed for another profile",
    words: ["ompi", "control", "revoke", "--profile", "work", "forest-"],
    expected: [workMemberWords],
  },
  {
    condition: "a membership profile value is pending",
    words: ["ompi", "control", "join", "--profile", "forest-"],
    expected: [],
  },
  {
    condition: "a revoke fingerprint is complete",
    words: ["ompi", "control", "revoke", workMemberWords, ""],
    expected: [],
  },
]) {
  test(
    `when ${condition}, completion offers only valid next choices`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const input = words

      // Act
      const candidates = complete(input)

      // Assert
      assert.deepEqual(candidates.toSorted(), expected.toSorted())
    }
  )
}

for (const action of ["identity", "join", "leave", "revoke"]) {
  test(
    `when typing ${action}, completion includes it in control and help`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const prefix = action.slice(0, -1)

      // Act and Assert
      assert.deepEqual(complete(["ompi", "control", prefix]), [action])
      assert.deepEqual(complete(["ompi", "control", "help", prefix]), [action])
    }
  )

  test(
    `when completing ${action} options, only profile and help are offered`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const words = ["ompi", "control", action, "--"]

      // Act and Assert
      assert.deepEqual(complete(words).toSorted(), ["--help", "--profile"])
    }
  )
}

test(
  "when a card path contains spaces, join completes it alongside pending fingerprints",
  { skip: !bashAvailable },
  (t) => {
    // Arrange
    const directory = mkdtempSync(join(tmpdir(), "ompi-completion-"))
    t.after(() => rmSync(directory, { recursive: true }))
    writeFileSync(join(directory, "forest card.ompi"), "")

    // Act and Assert
    assert.deepEqual(complete(["ompi", "control", "join", "forest"], directory).toSorted(), [
      "forest card.ompi",
      defaultPendingWords,
    ])
    assert.deepEqual(complete(["ompi", "control", "join", "./forest"], directory), [
      "./forest card.ompi",
    ])
  }
)
