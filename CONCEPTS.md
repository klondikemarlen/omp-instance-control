# Concepts

## Purpose

Give an operator or another OMP instance explicit scoped discovery, peer messaging, and safe restart/resume across participating Linux terminals. OMP owns message queueing and lifecycle settlement; ompi does not decide which agent owns a task.

## Ownership

| Boundary                                                              | Owner       |
| --------------------------------------------------------------------- | ----------- |
| Target selection, snapshot broadcasts, and outcomes                   | `cli/`      |
| Profile/config scope, launch identity, and wire validation            | `protocol/` |
| Private discovery records, Unix sockets, and foreground relaunch      | `linux/`    |
| Public extension registration, shutdown requests, and handoff capture | `omp/`      |
| Settlement, transcript persistence, teardown, and terminal release    | OMP core    |

A control endpoint belongs to a main interactive launch, not a subagent or persisted transcript. Instance identity changes on every boot, including native POSIX restart that can retain the PID. A launcher token binds a handoff to one child launch; it is not a network credential.

A user-facing launch selector may be a unique lowercase hexadecimal prefix of the current instance ID only when discovery covers the whole scope. Resolve it against a snapshot of the selected profile and its enrolled peers, retaining stale registrations when checking ambiguity. With incomplete discovery, require the full 32-character launch ID. No addressed request is sent until exactly one known record matches; protocol requests, result identities and restart correlation always use full IDs. A session ID identifies the persisted conversation instead and is not a restart selector.

## Resuming Work on a Pull Request

The shell helper answers “Where was I working on this PR?” rather than “Which chat mentioned it last?” This flow describes the selection policy for 5.4.0; 5.3.0 asks whenever several plausible conversations remain.

Think of `ompi control resume PR_URL` as a macro. If the local title check finds one exact match, it skips the prompt. Otherwise, it opens OMP in the same terminal and submits the search prompt for you. You can watch the search and clarify without starting over: “I meant the session that implemented the fix, not the one that reviewed it.”

`Resuming …` announces the choice. Once the saved conversation opens, your next message goes there, not to the lookup. If lookup exits without a selection, you're back at the shell; press **↑** then **Enter** to retry the same command.

```mermaid
flowchart TD
    A["ompi control resume"] --> B{"What did you pass?"}
    B -->|Session ID| R["Open with native OMP resume"]
    B -->|PR URL or /changes tab| T{"Did the local title check return one match for this repository?"}
    T -->|Yes| S["Show the chosen title or ID"]
    T -->|No or check unavailable| L["Open a temporary OMP lookup in this terminal"]
    L --> E{"What does the saved work show?"}
    E -->|One clear match| S
    E -->|Comparable work with reliable activity times| N["Choose the most recently active"]
    N --> S
    E -->|Evidence unclear or newest tied| Q["Ask which conversation you meant"]
    Q -->|You choose| S
    Q -->|You leave| X["Open nothing"]
    E -->|No supported match| C["Clarify in lookup or leave"]
    C -->|You give another clue| E
    C -->|You leave| X
    S --> R
```

Lookup stays in the selected profile but includes sibling worktrees. Only the temporary lookup sends candidate evidence to the configured model. A newer chat that merely asked about the PR or verified someone else's changes should not displace the conversation that implemented them. Recency matters **among comparable work**, not among all mentions.

## Settled Restart Handoff

1. The local client or, for group requests, the invoking profile's service reads a discovery snapshot and sends one request per selected instance.
2. The extension requires a live launcher and a persistent transcript path. Concurrent requests coalesce into one operation. A fresh session may not have materialized its allocated file yet; its request remains pending instead of being confused with an ephemeral session.
3. After acknowledgement flush and transcript persistence, the extension revalidates the current session/file/cwd/scope and requests public `ctx.shutdown()` once. It does not inspect idle state, register a checkpoint tool, send model messages, or decide whether work is finished.
4. OMP's interactive shutdown gate owns settlement. In the verified OMP 18.13.3 host, human `/queue` and `=>` prompts enter the normal follow-up queue; shutdown waits for these messages, admitted submissions, active work and pending async-result delivery. Long-running work can delay restart indefinitely. No separate queue persistence or arbitrary crash-survival guarantee is introduced.
5. During `session_shutdown`, the extension rechecks transcript persistence, context and explicit-exit precedence, then captures the exact session and cwd in a private atomic handoff only for an acknowledged, accepted shutdown. It removes its endpoint after recovery capture. A changed context or explicit user exit suppresses the handoff.
6. After successful child exit, the launcher validates and consumes the handoff once. An ordinary restart relaunches with inherited terminal streams, the current profile/config root and cwd, and the managed adapter. OMP resolves the session UUID within the saved transcript directory. Legacy child-only handoffs retain their existing argument handling.
7. The replacement reopens the saved conversation for input, without preparation or continuation messages. Observers require live status matching both `lastRestart.operationId` and `lastRestart.previousInstanceId`; disappearance or PID changes alone never prove completion.

### Emergency Restart

A trailing `now` addresses the owning native launcher, not the stalled adapter. The adapter publishes a private witness for the active session and revokes it before transitions. The launcher checks its own child, the current registration, the witness and the saved transcript. It relaunches only after its own verified interruption or a clean exit with the matching emergency handoff during grace. Replacement confirmation binds the conversation, directory, original launch and operation. The new adapter claims the continuation before delivery and never retries an uncertain submission. Composer recovery belongs to the host.

Normal exit without a handoff does not restart. Nonzero child exit and launcher termination signals prevent relaunch. A native OMP `/restart` can replace the child in-place; its new plugin binding clears a same-token handoff so a later `/exit` cannot replay it.

All user-facing restart forms use the distinct `restart-wrapper` action: bare `/ompi restart` selects only the invoking managed identity, while explicit ID/prefix and `all` targets use the scoped snapshot. The launcher advertises native-replacement capability; an absent capability refuses this action before shutdown, with no child-only fallback. Child-only and wrapper restart requests cannot coalesce into an operation with different semantics. After a successful child exit, the native launcher transfers validated scope, safe arguments, current session/cwd, recovery slot, and restart correlation in private single-use state and executes the installed wrapper. The same kernel-lock open-file description survives exec and is revalidated against the slot before launching OMP. Internal transfer variables are consumed, not forwarded to OMP. A failed exec reports an error instead of retrying or launching a duplicate session. Explicit exit precedence remains unchanged.

Installed-image observation requires a managed launch carrying its executing native identity and version. The Linux watcher checks the installed path at startup and every two seconds, with a two-second bounded version probe for a changed device/inode/size/mtime identity. It caches per-image outcomes and reports `available` without requesting restart. Listing reads cached state and never activates an update.

For an ordinary restart, the adapter checks that the installed executable is usable before requesting shutdown. A launcher advertising `supportsInstalledWrapperSelection` opens its original installed path after teardown, checks the opened file, and executes that descriptor. A package replacement before the open is selected; one after the open cannot redirect execution. A request supplying `nativeTarget` instead requires that exact image. With an older launcher, the adapter retains the admission-time pin. Duplicate requests inherit the first request’s selection. Native PID survival does not replace fresh OMP identity or operation correlation.

A matching explicit exit request from `omp-exit-command:exit-requested` takes precedence over an accepted restart. The event carries the active session ID; the adapter ignores malformed, unrelated-session, or non-main requests. A matching request suppresses the restart handoff, while OMP still owns settlement and teardown.

Before acknowledging a restart, the adapter records its operation privately for the owning launcher. After reaping the matching registered child, the launcher confirms `exited` after either a clean exit without a handoff or a terminal hangup that prevents relaunch. The outcome says the instance is gone without restarting, not why a clean shutdown was requested. A veto without a subsequent exit cannot produce a receipt. An acknowledgement that is lost remains unknown; clients never retry it automatically.

Before binding an endpoint, each instance writes a private registration handoff containing the launcher token, scope, fresh instance ID, and host PID. Native OMP restarts retain earlier identity handoffs even when the PID stays the same. Only after `cmd.Wait` has reaped the child does the launcher validate these handoffs and remove matching, unchanged private records/sockets. Cleanup uses the launch token and actual reaped child, not PID-existence guesses. Changed identities, unsafe paths, and legacy registrations without ownership proof are preserved; discovery itself remains read-only.

Explicit `cleanup` is the legacy migration boundary: it checks signal zero for `ESRCH` (positive process absence), requires a missing/refused Unix endpoint, and revalidates private record bytes and socket inode before unlinking. A present PID may be a reused process and is conservatively preserved; `EPERM` and other uncertainty are not proof of absence. Unsafe files fail without deletion, changed identities are preserved, and socket-only files lack sufficient ownership evidence. List and completion never invoke cleanup. No package installation script sweeps runtime state.

Ordinary restart observation has no deadline; emergency observation stops after 30 seconds. Ctrl-C stops watching without cancelling an accepted restart or killing OMP. Missing endpoints and status connections closed during teardown remain a `restarting` transition; malformed or uncorrelated acknowledgements remain unknown, never successful. If self accepted or its acknowledgement is unknown, the caller reports the snapshot without waiting for its own shutdown. If self refused, it watches accepted peers.

The installed controller can run in ordinary OMP without publishing an endpoint. Only a launcher-managed main terminal is a restart target. Installed and injected extension paths can both be bound by the host, even when they resolve to the same file. A synchronous claim on the public extension event bus gives that host one registration owner; shutdown releases the claim. It does not use PID identity, private registration state, or process-global ownership.

`/ompi take-over` prepares a manually invoked resume command for an ordinary-OMP session. It resolves configuration paths against the host process directory, shell-quotes the current persisted session and cwd, displays a copy-and-confirm dialog, and revalidates the snapshot before public shutdown. The command is stored through public `appendEntry` without injecting a model message. OMP still owns settlement; the user waits for the shell and pastes the prepared command. This is not automatic executable or terminal handoff, and the prepared snapshot is not rewritten if the user switches sessions during a pending exit.

## Fresh-Launch Handoff for Exit Plugins

The exit plugin owns intent, wrap-up, destination resolution, explicit approval, and timing. Use the public `pi.events` bus only from a cooperating trusted extension; the bus is not an authentication boundary. The plugin should display the resolved absolute directory in its approval dialog and prepare only after approval. The managed main TUI adapter responds synchronously by setting `result` on the supplied mutable object:

| Event                                       | Supply                     | Successful `result`              |
| ------------------------------------------- | -------------------------- | -------------------------------- |
| `omp-instance-control:fresh-launch:prepare` | `{ sessionId, directory }` | `{ status: "accepted", ticket }` |
| `omp-instance-control:fresh-launch:cancel`  | `{ sessionId, ticket }`    | `{ status: "cancelled" }`        |
| `omp-instance-control:fresh-launch:commit`  | `{ sessionId, ticket }`    | `{ status: "committed" }`        |

Use `ctx.sessionManager.getSessionId()` for `sessionId`; an absent `result` means unsupported, while `{ status: "refused", message }` means the managed adapter refused. Prepare only reserves an in-memory ticket; it never requests shutdown. Cancel on an abandoned intent. On the successful path, emit commit only when the final reply is complete and the plugin would otherwise request graceful shutdown. Commit revalidates the owning launch, active session, wrapper, and approved directory and calls public `ctx.shutdown()` itself. Do not also emit `omp-exit-command:exit-requested` or call shutdown. Refusal or cancellation is not permission to fall back to a plain exit on that intent.

A committed ticket wins over a queued managed restart. An unrelated plain exit, operator pre-close, or session switch invalidates the ticket. Only committed teardown of the matching main session followed by an explicit zero process exit can write the private handoff; Linux independently checks the original launch token and reaped child status and PID. The wrapper pins the approved directory's device and inode, consumes the handoff before re-execing its own verified native image, and reports failure without retrying. The replacement preserves profile/config scope and terminal, not original launch arguments or any conversation. A private per-launch settings overlay suppresses auto-resume for that initial child; normal startup trust still applies and the invoking shell's cwd is unchanged.

OMP's public `session_shutdown` event has no reason or request ID, and `ctx.shutdown()` does not return a completion receipt. The contract correlates the trusted plugin's commit, matching session teardown, explicit zero process exit, and the wrapper's successful wait. Native POSIX `/restart` normally replaces OMP using exec, which does not emit a JavaScript process exit event. This is not a general API for attributing simultaneous closes initiated by arbitrary extensions or future host close paths that share the same lifecycle observations.

## Managed Recovery Slots

A recovery slot identifies a persistent managed wrapper independently of its ephemeral control instance ID. The slot keeps the latest public session ID/file and cwd through lifecycle changes. Optional immutable names are aliases for these slots; they are not required for recovery or frozen transcript bookmarks.

`linux/restore.js` atomically captures private snapshots beneath the effective agent directory, outside runtime discovery state. The launcher supplies a stable slot ID and normalized resume arguments; the adapter adds the current OMP process identity. Snapshots retain explicitly selected transcript paths without moving or copying transcripts. An uncapturable current session invalidates its predecessor; an unmaterialized transcript stays quietly pending instead of reporting a startup error.

Recovery checkpoints freeze scoped active-slot membership, not a slot's future conversation. They include only persisted snapshots matching live scoped discovery records. Graceful shutdown excludes the closing slot; an empty checkpoint is meaningful. Default selection preserves a latest empty current-boot set, otherwise prefers the newest non-legacy previous-boot set unless that set is empty and current-boot data exists. It never searches older nonempty sets to override a newer empty set. Optional named slots remain explicitly available. Explicit checkpoint selection restricts membership. Automatic captures coalesce unchanged sorted membership within a boot; concurrent identical transitions share one immutable publication keyed by boot, predecessor and membership. Returning to earlier membership and manual captures retain distinct history. Retention keeps the newest ten checkpoints and protects the newest previous-boot checkpoint, with at most eleven total.

Native recovery validates the selected scope and paths, holds a per-slot kernel lock for the foreground launch, and refuses live or uncertain ownership. It rechecks the snapshot shown in confirmation under that lock rather than launching a changed conversation. Ordinary recoverable launches acquire the same lock. OMP inherits its descriptor before startup; closing the launcher's descriptor does not unlock a surviving child, even before the child records its identity. Launcher and OMP child identities include Linux boot ID, PID, and process start time. Neither a missing PID alone nor a vanished socket authorizes restore.

The slot lock protects the wrapper's choice, not OMP's subsequent selection. OMP 19.0.1 [resolves an explicit path](https://github.com/can1357/oh-my-pi/blob/f40f335845f0b136453d12fec8d6057011082766/packages/coding-agent/src/main.ts#L1336-L1363) to a [newer related continuation](https://github.com/can1357/oh-my-pi/blob/f40f335845f0b136453d12fec8d6057011082766/packages/coding-agent/src/session/session-listing.ts#L1071-L1123) when one exists. With `--restore`, OMP can then [register eligible interrupted children and resume the parent turn](https://github.com/can1357/oh-my-pi/blob/f40f335845f0b136453d12fec8d6057011082766/packages/coding-agent/src/task/restore.ts#L47-L84). Checking the resulting identity after work starts is too late. No supported OMP version has been established for managed interrupted-work execution: it requires a public way to bind or reject the approved session ID and file **before** either children or parent run. Until then, managed recovery requests transcript resume only.

Both command surfaces expose selection, optional naming, checkpoint history, and export. The OMP command prepares a scope-anchored quoted shell command and requests public graceful shutdown only after confirmation; the operator pastes it after terminal release. The native command performs final confirmation and ownership validation. Neither surface opens terminals or changes Ptyxis or Bash startup.

Legacy checkpoints have no verified managed-slot ownership. Retained entries remain review/export-only; their transcripts must still validate within the selected scope. Managed exports preserve slot locking through `ompi control restore slot`; legacy exports identify manual, unowned resumes. Neither recovery nor discovery scans old helper files.

## Failed Restart Recovery

A settled restart can still fail after OMP releases the terminal: the accepted native image may become unavailable, or the replacement OMP may fail to start. Admission checks reduce this risk but cannot make filesystem changes or process startup atomic. Acceptance and process creation are not proof that a replacement session is ready.

Before replacing the native wrapper, the launcher preserves a private exact-handoff record under the original agent directory's `instance-control/restore/failed-restarts/`, outside ephemeral launcher state. The record captures the accepted conversation, working directory, normalized launch arguments, profile/configuration scope, recovery slot, restart correlation, and transcript/directory filesystem identities. It omits internal launcher tokens and does not copy environment credentials; retained command-line arguments can themselves be sensitive and remain in private storage. The first observed launch error is retained without being overwritten by later recovery failures. The recovery command is printed before replacement so it also remains available if the new executable cannot report its own startup error.

After failure, repair the reported prerequisite and explicitly run the printed `ompi control recover /absolute/path/to/record.json` command in the affected shell. This shell-only command starts the recovered OMP in that terminal; it is not an in-OMP command or an automatic retry. It uses the record's original scope rather than the invoking shell's selected profile. It revalidates the transcript header and filesystem identity, directory identity and access, normalized arguments, current slot metadata when present, original process identities, and the existing per-slot lock. Missing, replaced, changed, live, or uncertain targets refuse launch without discarding the record. It never follows a slot to another conversation, uses an older executable, or submits preparation/continuation messages.

Records survive launcher-directory cleanup and failed recovery attempts. A normal zero-status exit of the resumed foreground session removes its record; merely starting a process does not. A subsequent settled restart retires the preceding record after preserving the next exact handoff. If that next capture fails, the launcher retains the preceding record and stops relaunch with an error. While a resumed session runs, its inherited slot lock prevents concurrent recovery. Manual recovery rechecks the record under that lock so an already consumed record cannot authorize another launch. No discovery, completion, installation, or background process replays recovery records. If initial exact capture is unavailable, the launcher reports that limitation rather than promising a recovery command. Transcript contents remain in the original OMP file; records are not transcript backups and cannot recover a deleted or corrupted conversation.

## Version 1 Contract

The 1.0 line establishes the Linux native-wrapper and public-adapter command contract: ordinary OMP passthrough; explicit scoped discovery, settled restart/resume, addressed `send`/`steer`, and manual recovery. Public commands and wire/storage schemas evolve deliberately; unsupported platforms and private host APIs do not become supported merely because the major version changes.

Version 1 does not promise instantaneous restart, survival of arbitrary in-memory work, authenticated agent identity, durable message delivery, automatic relaunch recovery, or freedom from host/filesystem failures. A live correlated replacement is still required for restart completion. The wider historical restart incident and retired checkpoint instructions remain tracked in [#79](https://github.com/klondikemarlen/omp-instance-control/issues/79); a scoped recovery release does not attribute those earlier closures.

## Scope and Trust

Scope includes OMP config root, normalized profile, and effective agent directory. Default-profile `PI_CODING_AGENT_DIR` overrides remain distinct; named profiles ignore that override, as OMP does. The Linux transport chooses its own private runtime path. Shared client code receives a transport object and never constructs Linux socket paths.

Directories are private, owned by the current user, and have trusted non-writable ancestors. Records and sockets are private. Symlink paths and unsafe permissions are rejected. These controls protect against other Unix users, not processes already running under the same account.

[Pairing](_Design/control-group/README.md) links exact scopes, not logins, terminals or paths. `linux/group/` owns the profile key, pinned route and roster. Members have equal rights. The invoking profile's service runs its live requests directly against its peers. The receiving service verifies the shared roster revision and redeems a one-use admission for that exact request before resolving its own local endpoint. Withdrawal prevents new admissions, not work already admitted. A separate conversation token changes on a session switch, so an in-flight command cannot follow the terminal to another conversation.

The invoking profile's service observes accepted restarts independently of the caller. Batch progress is in memory; if that service stops, check live replacement identities rather than assuming completion or resubmitting. [Membership decisions](_Design/control-group/README.md#one-membership-decision) persist separately.

## Reload Versus Restart

Resource discovery/MCP reconnects are not extension-module reload or executable upgrade. OMP 18.8.7's `/reload-plugins` retained an edited extension module in the original isolated investigation; native `/restart` loaded it anew while preserving the session and terminal.

This helper implements restart only. It loads code/configuration present on disk at the next launch, without performing package installation or executable upgrades. Unwrapped, ephemeral, or never-materialized sessions cannot claim restart/resume through the helper.

### OMP Auto-Update Boundary

OMP's [auto-update setting](https://github.com/can1357/oh-my-pi/blob/v18.17.0/packages/coding-agent/src/modes/settings.ts#L1312-L1330) is opt-in. When enabled, [interactive startup](https://github.com/can1357/oh-my-pi/blob/v18.17.0/packages/coding-agent/src/main.ts#L737-L760) starts or follows a [detached updater](https://github.com/can1357/oh-my-pi/blob/v18.17.0/packages/coding-agent/src/cli/auto-update.ts) that installs through the owning installer, including Homebrew. The worker updates files on disk and reports readiness; it does not restart the current session. The native ompi package and its bundled adapter remain separately installed. No second OMP installer, updater-state-file dependency, or automatic restart policy belongs in this wrapper.

Use OMP's `/restart` in the current terminal when only OMP needs to pick up an upgraded executable. Since [OMP 18.22.2](https://github.com/can1357/oh-my-pi/pull/19529), restart can select the upgraded launcher even if the old Homebrew Cellar binary still exists. It replaces OMP, not its parent ompi process. To adopt a new native wrapper or request and confirm another terminal's replacement, use `/ompi restart` or `ompi control restart` with the appropriate target.

## Host API Dependency

In OMP 19.0.1, native peers join a [room for their project directory](https://github.com/can1357/oh-my-pi/blob/v19.0.1/packages/coding-agent/src/irc/mesh.ts#L136-L145). Its [PID roster and agent outputs](https://github.com/can1357/oh-my-pi/blob/v19.0.1/packages/coding-agent/src/internal-urls/agent-protocol.ts#L342-L380) support collaboration, not selection across projects or proof that a particular restart completed. A PID alone is insufficient: ompi requires the live replacement to report the expected operation ID and previous launch ID. See the [wrapper removal criteria](README.md#temporary-ownership-and-upstream-removal) and the [upstream request for scoped reload](https://github.com/can1357/oh-my-pi/issues/6458).

Versioned source contracts:

- [Extension context](https://github.com/can1357/oh-my-pi/blob/v18.17.0/packages/coding-agent/src/extensibility/extensions/types.ts): public `shutdown()`, current `cwd`, read-only session access, and session lifecycle events. Built-in `/restart` does not imply a public extension restart method.
- [Interactive lifecycle](https://github.com/can1357/oh-my-pi/blob/v18.17.0/packages/coding-agent/src/modes/interactive-mode.ts): OMP owns the settled shutdown-request path, native restart, and terminal teardown. The internal `restart()` implementation is not a supported extension request API.
- [Extension flag binding](https://github.com/can1357/oh-my-pi/blob/v18.17.0/packages/coding-agent/src/extensibility/extensions/loader.ts): public `getFlag()` remains scoped to the calling extension; parsed cross-extension flags remain runtime metadata rather than a supported public contract.

An isolated OMP 18.12.2 launch with the installed 0.8.1 wrapper verified graceful shutdown, correlated replacement, preserved session ID/file/cwd, and normal-exit endpoint cleanup. A separate extension's flag remained unavailable through public `getFlag()`. This audit does not replace the historical 18.8.7 module-reload experiment above with an unobserved claim about current `/reload-plugins` behavior.

The launcher does not duplicate OMP's settlement predicate, abort tools, kill sibling instances, inject lifecycle keystrokes, or import private OMP internals.

### Resume-Only Restart Decision

An ordinary managed `restart` or `restart all` without `now` means settle and exit through OMP, then reopen the exact saved transcript in the same terminal, working directory, and profile/config root. Use OMP's native `-r UUID` selector and scope the lookup to the saved transcript directory, including for transcripts outside the default session store. Do not reconstruct the original launch command or carry its startup arguments into the replacement. Because this path doesn't reinterpret startup arguments, it does not need OMP's parsed extension-flag metadata. Confirm completion only when the matching fresh managed instance is online.

OMP can redirect a resume to a related transcript. If the replacement's public session ID, file, directory, or configuration scope does not match the handoff, the adapter requests shutdown without registering it as the replacement. The controller reports a failure instead of crediting a different conversation. Emergency `now` uses the same resume contract with the session ID verified by the owning launcher. Older launchers that reconstruct launch arguments still require the compatibility guard.

### Parsed Extension-Flag Compatibility Decision

This guard applies to paths that reconstruct startup arguments. Preserve normal spaced OMP arguments and keep the wrapper additive. The wrapper does not register built-in flags. OMP permits extensions to override their names; for example, a boolean extension flag named `plan` makes `--plan "startup prompt"` submit that text instead of consuming it as the built-in value.

Public `getFlag()` only sees flags registered by the calling extension, not other plugins; this was originally verified on 18.8.7 and rechecked on 18.12.2. The explicit compatibility decision is to read the private `pi.runtime.flagValues` map at `session_start`, without modifying it or registering observer flags. The [host implementation](https://github.com/can1357/oh-my-pi/blob/v18.12.2/packages/coding-agent/src/extensibility/extensions/loader.ts) owns this parsed map. If its shape is unavailable, or it contains an extension value for a built-in name used by the launch, refuse controlled restart before shutdown. Same-type collisions are rejected too: value type alone does not prove identical parsing or path semantics.

The map contains values, not every registration: unused flags without defaults are absent. Do not treat absence as proof that a flag name is unregistered. The wrapper loads its adapter with `-e` (or an inline trusted-extension option), resumes through OMP's `-r` alias, and sets the child's actual process cwd after removing the original cwd selector. Short options are not extension-shadowable in the verified host parser. Reject incomplete or flag-looking spaced string values; inline values keep consumption explicit without changing normal spaced options such as `--model MODEL`.

This is a private metadata dependency, not a supported host API. Lifecycle actions still use public `ctx.shutdown()`. Paths that still reconstruct startup arguments keep the guard until OMP supplies public parsed-flag metadata or owns restart argument selection. Do not extend the exception to other internals.

`ompi` is an additive native wrapper, not a replacement OMP runtime. Standard commands and arguments pass to the installed `omp`; the reserved `control` namespace provides additional control and recovery interfaces, while `/ompi` exposes them directly inside OMP. The JavaScript adapter remains host-loaded package data. Temporary relaunch/argv, adapter, and discovery responsibilities have separate [upstream removal criteria](README.md#temporary-ownership-and-upstream-removal). Remove each when the corresponding supported OMP contract preserves its invariants; remove the wrapper entirely when standard OMP covers the complete outcome.

## Platform Scope

Linux, including Ubuntu, is the only supported platform. Future macOS/Windows implementations must introduce their own concrete platform boundary and focused checks; no speculative adapters or scattered shared-code platform branches are included.
