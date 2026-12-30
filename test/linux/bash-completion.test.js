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

test("when typing a list query flag, completion offers --query", { skip: !bashAvailable }, () => {
  // Arrange
  const words = ["ompi", "control", "list", "--q"]

  // Act
  const candidates = complete(words)

  // Assert
  assert.deepEqual(candidates, ["--query"])
})

test(
  "when list already has a query expression, completion offers only JSON and profile options",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "list", "--query", "length(@)", "--"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates.toSorted(), ["--json", "--profile"])
  }
)

test("when typing a control action prefix, resume is offered", { skip: !bashAvailable }, () => {
  // Arrange
  const words = ["ompi", "control", "resu"]

  // Act
  const candidates = complete(words)

  // Assert
  assert.deepEqual(candidates, ["resume"])
})

test("when typing a control help topic prefix, resume is offered", { skip: !bashAvailable }, () => {
  // Arrange
  const words = ["ompi", "control", "help", "resu"]

  // Act
  const candidates = complete(words)

  // Assert
  assert.deepEqual(candidates, ["resume"])
})

for (const target of ["https://github.com/org/repo/pull/1", "019abcde"]) {
  test(
    `when resume has target ${target}, completion offers only --profile`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const words = ["ompi", "control", "resume", target, "--"]

      // Act
      const candidates = complete(words)

      // Assert
      assert.deepEqual(candidates, ["--profile"])
    }
  )
}

test(
  "when restart needs a target, completion offers all and the default profile's instance",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restart", ""]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates.toSorted(), ["a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1", "all"])
  }
)

test(
  "when restart selects the work profile, completion offers all and only that profile's instances",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restart", "--profile", "work", ""]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates.toSorted(), [
      "all",
      "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2",
      "b2c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3",
    ])
  }
)

test("when restart targets all instances, completion offers now", { skip: !bashAvailable }, () => {
  // Arrange
  const words = ["ompi", "control", "restart", "all", ""]

  // Act
  const candidates = complete(words)

  // Assert
  assert.deepEqual(candidates, ["now"])
})

test(
  "when a restart instance prefix is followed by n, completion finishes now",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restart", "a1", "n"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["now"])
  }
)

test("when restart ends in now, no further targets are offered", { skip: !bashAvailable }, () => {
  // Arrange
  const words = ["ompi", "control", "restart", "all", "now", ""]

  // Act
  const candidates = complete(words)

  // Assert
  assert.deepEqual(candidates, [])
})

test(
  "when restart already has --json=true, completion offers only --profile",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restart", "all", "--json=true", "--"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["--profile"])
  }
)

test(
  "when a restart profile is named all, completion still offers all as a target",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restart", "--profile", "all", "a"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["all"])
  }
)

test(
  "when restart is waiting for a profile name, completion offers no options",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restart", "all", "--profile", "--j"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test(
  "when restart already has --profile=work, completion offers only --json",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restart", "all", "--profile=work", "--"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["--json"])
  }
)

test(
  "when restart passes the end-of-options delimiter, completion offers no options",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restart", "all", "--", "--n"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test("when typing --n for cleanup, no options are offered", { skip: !bashAvailable }, () => {
  // Arrange
  const words = ["ompi", "control", "cleanup", "--n"]

  // Act
  const candidates = complete(words)

  // Assert
  assert.deepEqual(candidates, [])
})

for (const action of ["send", "steer"]) {
  test(
    `when typing ${action} options before the target, completion offers JSON and profile options`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const words = ["ompi", "control", action, "--"]

      // Act
      const candidates = complete(words)

      // Assert
      assert.deepEqual(candidates.toSorted(), ["--json", "--profile"])
    }
  )

  test(
    `when ${action} message text starts with --, completion offers no options`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const words = ["ompi", "control", action, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--"]

      // Act
      const candidates = complete(words)

      // Assert
      assert.deepEqual(candidates, [])
    }
  )
}

test(
  "when send selects a profile inline, completion offers only its matching running instance",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "send", "--profile=work", "b2"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["b2c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"])
  }
)

test(
  "when steer selects a profile with a separate argument, completion offers only its matching running instance",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "steer", "--profile", "work", "b2"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["b2c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"])
  }
)

test(
  "when send is waiting for a profile name, completion offers no options",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "send", "--profile", "--"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test(
  "when typing the retired work action prefix, completion offers no actions",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "wo"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test(
  "when typing the retired work prefix as a help topic, completion offers no topics",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "help", "wo"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test(
  "when the retired work action is entered, completion offers no arguments",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "work", ""]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test(
  "when typing an option for restore checkpoint, completion offers only --profile",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restore", "checkpoint", "--"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["--profile"])
  }
)

test(
  "when restore list already has --json, completion offers only --from and --profile",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restore", "list", "--json", "--"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates.toSorted(), ["--from", "--profile"])
  }
)

test(
  "when restore checkpoint is entered, completion offers no positional arguments",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "restore", "checkpoint", ""]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test(
  "when typing a join fingerprint prefix, completion offers the matching pending fingerprint",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "join", "forest-"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["forest-silver-ocean-stone-breeze"])
  }
)

test(
  "when join selects the work profile, completion offers only its matching pending fingerprint",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "join", "--profile=work", "forest-"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["forest-silver-ember-stone-breeze"])
  }
)

test(
  "when typing an unknown join fingerprint, completion offers no fingerprints",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "join", "unrecognized-fingerprint"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test(
  "when revoke selects the work profile, completion offers its matching member fingerprint",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "revoke", "--profile", "work", "forest-"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, ["forest-silver-meadow-stone-breeze"])
  }
)

test(
  "when join is waiting for a profile name, completion offers no fingerprints",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "join", "--profile", "forest-"]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

test(
  "when revoke already has a fingerprint, completion offers no more fingerprints",
  { skip: !bashAvailable },
  () => {
    // Arrange
    const words = ["ompi", "control", "revoke", "forest-silver-meadow-stone-breeze", ""]

    // Act
    const candidates = complete(words)

    // Assert
    assert.deepEqual(candidates, [])
  }
)

for (const action of ["identity", "join", "leave", "revoke"]) {
  test(
    `when typing a control action prefix for ${action}, completion offers the action`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const words = ["ompi", "control", action.slice(0, -1)]

      // Act
      const candidates = complete(words)

      // Assert
      assert.deepEqual(candidates, [action])
    }
  )

  test(
    `when typing a help topic prefix for ${action}, completion offers the topic`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const words = ["ompi", "control", "help", action.slice(0, -1)]

      // Act
      const candidates = complete(words)

      // Assert
      assert.deepEqual(candidates, [action])
    }
  )
}

test("when completing identity options, only help is offered", { skip: !bashAvailable }, () => {
  // Arrange
  const words = ["ompi", "control", "identity", "--"]

  // Act
  const candidates = complete(words)

  // Assert
  assert.deepEqual(candidates, ["--help"])
})

for (const action of ["join", "leave", "revoke"]) {
  test(
    `when completing ${action} options, only profile and help are offered`,
    { skip: !bashAvailable },
    () => {
      // Arrange
      const words = ["ompi", "control", action, "--"]

      // Act
      const candidates = complete(words)

      // Assert
      assert.deepEqual(candidates.toSorted(), ["--help", "--profile"])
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
    const words = ["ompi", "control", "join", "forest"]

    // Act
    const candidates = complete(words, directory)

    // Assert
    assert.deepEqual(candidates.toSorted(), [
      "forest card.ompi",
      "forest-silver-ocean-stone-breeze",
    ])
  }
)

test(
  "when a join card prefix starts with ./, completion offers only the relative path",
  { skip: !bashAvailable },
  (t) => {
    // Arrange
    const directory = mkdtempSync(join(tmpdir(), "ompi-completion-"))
    t.after(() => rmSync(directory, { recursive: true }))
    writeFileSync(join(directory, "forest card.ompi"), "")
    const words = ["ompi", "control", "join", "./forest"]

    // Act
    const candidates = complete(words, directory)

    // Assert
    assert.deepEqual(candidates, ["./forest card.ompi"])
  }
)
