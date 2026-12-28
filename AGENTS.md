# Project Guidance

## Scope

This project owns local control of participating OMP instances through the native Go `ompi` wrapper and a host-loaded JavaScript adapter using public lifecycle APIs. Bare `ompi` launches standard OMP; ordinary OMP commands pass through. Normal same-terminal restart/resume uses OMP's safe settled boundary. Resource-only refresh remains unavailable. Do not add placeholder actions or unobserved installation claims.

Linux is the initial target. macOS and Windows are possible future extensions, not supported platforms.

## Organization

Follow omp-send-context's integration-oriented layout. Keep OMP host integration in `omp/`, shared client behavior in `cli/`, wire contracts in `protocol/`, and Linux-specific transport, filesystem, permissions, and process behavior in `linux/`. Group tests under `test/<integration>/`.

Keep shared code independent of Linux paths. Do not scatter `process.platform` branches or add speculative macOS/Windows adapters. Introduce only the smallest boundary required by real behavior.

## Lifecycle Invariants

- For a graceful restart, OMP owns settlement, transcript persistence, teardown, and terminal release. The launcher owns relaunch and argument selection after successful exit; do not duplicate OMP's idle predicate. Never escalate an ordinary restart because time elapsed.
- Do not equate `turn_end`, `agent_end`, or `ctx.isIdle()` alone with session settlement; background work and queued submissions can still wake the agent.
- Never kill another instance or inject terminal keystrokes to imitate a lifecycle API.
- Only an operator's explicit trailing `now` may authorize a managed launcher to interrupt its **own child** after a bounded grace period and recover after that specific interrupted exit. Before interrupting, the launcher must independently establish the current launch, scope, recoverable conversation and directory. Refuse uncertain targets. A controller must never signal a PID obtained from discovery. An unrelated crash, signal, or explicit exit is not restart authorization.
- Restore recoverable drafts as unsent input in the same conversation; never treat an attachment label as its payload. Send a continuation only to a confirmed replacement for the interrupted operation. Do not submit the draft, repeat an ambiguously acknowledged continuation, or claim unpersisted work survived.
- Use a fresh instance identity per launch. PID alone is not an identity: native POSIX restart can retain the PID.
- Resource refresh does not imply extension-code reload or executable upgrade.
- Preserve profile/config-root boundaries by default. Cross-profile selection must be explicit.
- Track the host dependency in [can1357/oh-my-pi#6458](https://github.com/can1357/oh-my-pi/issues/6458). Do not invent supported host methods or depend on private OMP internals without an explicit design decision.
- Ordinary managed `restart` and `restart all` without `now` use the [resume-only contract](CONCEPTS.md#resume-only-restart-decision): reopen the exact saved conversation in its current directory and profile/config root, without reconstructing startup arguments. The resume-only path does not require parsed extension-flag metadata.
- For paths that still reconstruct startup arguments, retain the [parsed-flag compatibility guard](CONCEPTS.md#parsed-extension-flag-compatibility-decision). Only read `pi.runtime.flagValues` at `session_start`; refuse if the map is missing, a parsed extension flag shadows a used built-in, or string argument consumption is ambiguous. Do not register observer flags or extend the exception to other internals.

## Delivery Standards

- Create an issue with acceptance criteria before implementation. Record learner coverage; manual project setup does not itself justify a learner issue.
- Use `issue-<number>/<outcome-slug>` branches and linked pull requests. Self-review the complete diff, record focused QA, resolve feedback, and merge using a merge commit.
- Use title case for issue, pull request, and Markdown headings, preserving identifiers and acronyms.
- Commit subjects follow `:emoji: Imperative outcome.` Keep configuration, dependencies, documentation, and unrelated implementation changes in separate commits; run `check-commit-scope` after staging.
- Prefer readable Go for the native command and ES modules for host-loaded adapter code. Keep functions and control flow small; avoid speculative frameworks or service abstractions.
- Keep import groups contiguous with one blank line between groups. Use one blank line between unrelated logical blocks. Prefer `Promise.withResolvers()` for event-based completion.
- Run gofmt, Go behavior checks/vet, Prettier, and `git diff --check`. Keep Go package tests beside the native code they exercise; keep adapter integration tests under `test/<integration>/`. Exercise real isolated multi-instance OMP terminals for lifecycle changes.
- Keep credentials, environment files, sockets, and session/runtime state out of Git. Do not create `.envrc.example`.
- Publish Ubuntu 26.04 (Resolute) amd64 packages only through OBS project `home:klondikemarlen:omp-instance-control`, package `omp-instance-control`, repository `xUbuntu_26.04`. Build from the reviewed release checkout and verify the signed APT index and released package before announcing availability. Keep the old Launchpad PPA available to existing users; do not upload new packages there or use a trial archive for production.
- Do not modify configured model routes. Runtime release QA must uninstall the isolated QA installation, install the released artifact, verify its version, then exercise behavior and autocomplete in fresh OMP processes; current processes retain loaded modules.

## Development Checks

```bash
npm ci
npm test
npm run check
npm run build
git diff --check
```
