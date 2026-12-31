# Changelog

## Unreleased

- In 8.1.0, if group membership cannot be checked before submission, `restart all` and `restart all now` request restarts only for the selected profile's local sessions. The shell command reports incomplete coverage and exits nonzero. Acceptance does not confirm a replacement. Check `ompi control list` from another terminal before retrying.
- Group lists and restarts show account headings. Names are display hints, not targets or proof of identity. Use launch IDs for control and the full fingerprint from `list` for revocation.

## 8.0.0

- **Breaking change in 8.0.0:** every member of an existing or new group can add or revoke any other member. [Upgrade the group together](_Design/control-group/README.md#migration-from-the-home-based-roster) while the former homes are reachable. Migration is automatic and one-way: reinstalling 7 cannot read converted membership state. No new approvals are required for the upgrade. After migration, reachable peers can work without the founder. Use full launch IDs when discovery is incomplete.
- Merging groups or leaving requires all member services to be reachable, including yours. Only `revoke` can remove an offline profile; every remaining service must be reachable. Running reciprocal `join` again for connected profiles confirms the connection without changing membership.

## 7.0.1

- When `join` refuses a request because the current profile lacks administrator authority, it identifies the administrator by fingerprint or explains that the administrator has left.

## 7.0.0

- **Breaking change:** use `ompi control join USER@HOST` or `/ompi join USER@HOST` on both sides instead of exchanging files, words or codes. Local accounts need no login to one another. Different machines need existing noninteractive SSH access in both directions and private routes. Existing memberships remain valid. Restart unfinished invitations with the new commands.
- `ompi control identity` and `/ompi identity` only display the active profile's identity. Redirecting output no longer creates an invitation.

- Pair trusted OMP profiles across Linux accounts and private networks. Once paired, live controls including `restart all` span the entire group. Use `leave` for your profile or `revoke` for another member.

- Keep the original OMP config directory setting on restart so OMP can restore the saved model from the same configuration.

- Ordinary managed restart uses OMP's native UUID resume, with lookup scoped to the saved transcript directory.

- Restore `ompi control restart` and `restart all` on OMP 19.8.15. Ordinary restart lets OMP settle and resumes the saved conversation in the same directory and profile without replaying startup arguments.

## 5.4.2 - 2026-12-16

- `ompi control version` now matches the installed Ubuntu package version.

## 5.4.1 - 2026-12-16

- Restart progress counts targets that close without restarting as exited, even without an exit plugin. A missing endpoint alone still leaves the restart pending.

## 5.4.0 - 2026-12-07

- Shell PR resume prefers the most recently active conversation among comparable work and names the selected conversation before opening it. Unclear evidence or an unresolved tie still calls for your choice.

## 5.3.0 - 2026-12-07

- From a shell, pass the PR URL or its `/changes` tab to `ompi control resume`. A unique saved title such as `PR#957: Show error pages` in the matching repository opens directly by session ID. Otherwise, a visible OMP prompt helps find the conversation. You can clarify the search or leave without resuming.

## 5.2.1 - 2026-12-07

- Shell PR resume names the PR while searching. When several conversations match, compare descriptions of their work before choosing one.

## 5.2.0 - 2026-12-04

- Shell PR resume now uses headless OMP to find conversations that worked on a PR, including reviews that did not create it or push commits. Direct session IDs still bypass lookup.

## 5.1.0 - 2026-12-03

- `ompi control resume` accepts a session ID or GitHub PR URL. A PR lookup searches across worktrees and asks for a choice only when several sessions match. Both inputs use ordinary OMP resume by ID.

## 5.0.1 - 2026-12-03

- Restart progress counts confirmed explicit exits separately from restarted and pending targets. A missing endpoint alone still leaves the restart pending.

## 5.0.0 - 2026-12-02

- Use `ompi control restart ID|all now` from another terminal when a plugin stalls. The confirmed replacement continues from the saved conversation; unsaved work and drafts may be lost. `/ompi restart now` selects the invoking terminal.
- Remove `--no-wait`. A shell tool no longer waits for its own session to restart if it accepted or its acknowledgement is unknown. Normal restart remains graceful and message-free.

## 4.2.3 - 2026-12-02

- `ompi control resume` can prepare the PR picker in a fresh OMP 19.4.1 conversation.

## 4.2.2 - 2026-12-02

- If a restart is refused while a shell PR resume is waiting in the editor, pressing Enter still opens the conversation picker.

## 4.2.1 - 2026-12-01

- Short terminals reserve space for pending restarts without splitting directory groups.

## 4.2.0 - 2026-12-01

- Restart progress groups instances by working directory.
- Peer messages show a compact preview. Press Ctrl+O to expand or collapse them.

## 4.1.0 - 2026-12-01

- `ompi control list --query EXPRESSION` filters and projects peer discovery with built-in JMESPath. The result is JSON, including when it is a single value.

## 4.0.0 - 2026-12-01

- Removed `ompi control work` and `/ompi work`. To reach a peer, look up its live project and title with `list` (`--json` for filtering), then `send` to its instance ID. Existing work claims are left on disk but are no longer read, including during PR resume.

## 3.2.2 - 2026-11-30

- Advisors started inside a managed OMP terminal no longer report a launcher identity error. The parent terminal keeps control of its session.

## 3.2.1 - 2026-11-30

- A client that disconnects without reading a status reply no longer interrupts the managed terminal with a connection-reset error. The terminal remains available for subsequent requests.

## 3.2.0 - 2026-11-27

- A cooperating trusted exit plugin can request a fresh managed session in an approved directory in the same terminal. The handoff requires a correlated clean exit and does not resume an existing conversation, even with automatic resume enabled.

## 3.1.1 - 2026-11-27

- `/ompi restart` now distinguishes acceptance from completion when it selects the invoking terminal. It shows how to check status from another terminal without interrupting the target. This does not change when OMP shuts down.

## 3.1.0 - 2026-11-27

- `ompi control list` and `/ompi list` show the OMP version each terminal is actually running, so you can choose which terminals to restart after an update. Unknown versions are labeled in the human lists and omitted from JSON, where `data.ompVersion` is separate from the wrapper version.

## 3.0.1 - 2026-11-27

- The initial `/ompi` completion menu keeps `restore` visible and omits `cleanup` and `take-over`. Both commands still appear when you type their prefixes and in `/ompi help`.

## 3.0.0 - 2026-11-26

- From a shell, use `ompi control resume PR_URL`. Inside a managed terminal, `/ompi resume PR_URL` replaces `/ompi work resume PR_URL`. Both resume conversations from the current working directory without taking them from another terminal. For a match in another directory, use OMP's native `/resume` picker.

## 2.2.0 - 2026-11-25

- In a managed terminal, use `/ompi work resume PR_URL` to find the original saved conversation by a work claim or recorded PR creation. Confirm the match to continue there without copying a session ID.

## 2.1.1 - 2026-11-25

- When a package upgrade replaces `ompi` while a normal restart is waiting, the terminal resumes the same conversation using the wrapper installed at relaunch. Start with the updated wrapper and adapter to get this behavior; installing the package does not change a restart already handled by older code.
- Manual recovery and restore use the saved configuration root for plugin discovery. If a previous recovery reopened your transcript without your usual plugins, the plugins were not uninstalled; a fresh restore with the corrected wrapper uses the saved root.

## 2.1.0 - 2026-11-24

- After an unexpected terminal closure, inspect `instance-control/restart-diagnostics-v1/` under the affected profile’s agent directory. Each JSON file shows one operation’s last observed stage and any recorded exit code, signal or error category. An unfinished stage is not a diagnosis.
- Snapshots stay local, independent of usage counting and recovery. There are at most 256 slots, selected by the first two hex digits of the previous instance ID; a newer observation in the same slot replaces its contents. No terminal text, arguments or project paths are collected.
- The 256-slot limit applies to completed JSON snapshots. Terminating a writer during an atomic update can leave a private `.tmp` file; it is not a completed observation.

## 2.0.1 - 2026-11-23

- Native restart progress shows elapsed durations with explicit units instead of clock notation.

## 2.0.0 - 2026-11-23

### Removed

- Removed `restore import-legacy` from the native and slash commands. Existing helper files are untouched; previously imported checkpoints can still be listed and exported.

### Added

- Set `OMPI_USAGE=1` to count local feature invocations. Read totals with `ompi control usage` or `ompi control usage --json`. No arguments are recorded and nothing is uploaded.

## 1.2.1 - 2026-11-20

### Fixed

- Managed restart and recovery no longer replay OMP's `--restore` option. An explicit native restore applies only to the launch that requested it.

## 1.2.0 - 2026-11-20

### Added

- `ompi control work` and `/ompi work` let a conversation claim a GitHub issue or pull request. Lookups show current launch IDs, conflicts, and offline claims without sending a message.

## 1.1.0 - 2026-11-19

### Added

- `ompi control list` and `/ompi list` group peers by project and show live session titles beside their launch IDs. Use `--json` for version diagnostics and restart history.

## 1.0.2 - 2026-11-09

### Changed

- Show peer messages as an unboxed two-line preview with expandable full text, preserving their peer-not-user context and transcript content.
- Explain how OMP auto-updates reach new and existing terminals, distinguish OMP from native ompi versions, and refresh the upstream lifecycle ownership assessment for OMP 18.17.0.

## [1.0.1](https://github.com/klondikemarlen/omp-instance-control/pull/86) - 2026-11-03

### Fixed

- Retain the preceding exact recovery record and stop a chained restart if the next handoff cannot be preserved.

## [1.0.0](https://github.com/klondikemarlen/omp-instance-control/pull/85) - 2026-11-03

### Added

- Recover an exact failed restart with `ompi control recover FILE`. Private recovery records survive native replacement and OMP startup failures; manual recovery preserves the original conversation, directory, launch arguments, profile/configuration scope, and recovery slot, and refuses changed or unavailable targets.

### Changed

- Establish the 1.0 Linux command contract and document its settlement, messaging, manual-recovery, and host-dependency boundaries. No automatic retries, fallback executables, or model-generated checkpoint prompts are introduced.

## [0.21.0](https://github.com/klondikemarlen/omp-instance-control/pull/84) - 2026-11-03

### Changed

- Use `ompi control send ID MESSAGE` to queue a message and `ompi control steer ID MESSAGE` to redirect active work, with matching `/ompi` verbs and relevant completions. The `--steer` option is removed; delivery and acknowledgement semantics are unchanged.

## 0.20.0 - 2026-11-02

### Added

- Send messages to one participating terminal through `ompi control send` or `/ompi send`. Queue behind current work by default, or choose `--steer` to redirect it; idle delivery starts a turn. Submission acknowledgements do not claim task completion.

## 0.19.1 - 2026-11-02

### Fixed

- Keep the existing terminal open when its restart working directory is unavailable, including while waiting for the transcript to become persistent.

## 0.19.0 - 2026-10-30

### Changed

- Use word-based restore operations in Bash and `/ompi`: `list`, `history`, `checkpoint`, `slot`, `from`, `export`, and `import-legacy` replace operation flags. Relevant modifiers remain options; `name NAME` preserves saved names matching an operation.

### Fixed

- Recover current-boot sessions when an empty older-boot checkpoint would otherwise hide them, while preserving intentional empty sets and exact checkpoint selection.
- Reuse unchanged automatic recovery membership, including concurrent captures, without dropping real membership transitions or manual checkpoints.

## 0.18.1 - 2026-10-30

### Fixed

- Show concise cleanup totals instead of listing every retained PID; keep removal and failure details visible and complete safety reasons in JSON.

## 0.18.0 - 2026-10-28

### Changed

- Notify about installed updates without restarting terminals automatically; choose the current terminal, one peer, or an explicit scoped `all` when ready.
- Let OMP finish active work and queued typed prompts before restart, then reopen the saved conversation for input without model-generated checkpoint, preparation or continuation messages.
- Preserve accepted native-image identity while waiting for shutdown; refuse a later binary replacement rather than silently changing the pending operation.

## 0.17.2 - 2026-10-28

### Changed

- Shorten active-session restart instructions and ask for a brief actionable checkpoint; retain the saved checkpoint in the continuation and keep idle restarts message-free.
- Keep the installed native version and update-accepted notification without the settlement jargon. Acceptance still does not mean restart has completed.

## 0.17.1 - 2026-10-28

### Fixed

- Restart idle managed terminals without starting preparation or continuation model turns, including when a provider is unavailable. Active and queued work retains cooperative checkpointing and OMP-owned settlement.

## 0.17.0 - 2026-10-27

### Added

- Ask active agents to pause and checkpoint unfinished work before a safe restart, then submit one correlated continuation in the resumed conversation without repeating completed effects.
- Show cooperative preparation, restart, continuation and concrete blocked outcomes in native and in-OMP controls. Report missing checkpoints after about a minute without forcing shutdown.
- Require stable OMP 18.13.2 or newer for non-interrupting cooperative delivery; preserve normal launch and peer controls on older hosts. Ambiguous continuation admission blocks rather than automatically sending again.

## 0.16.0 - 2026-10-27

### Added

- Detect installed native `ompi` replacements automatically in capable managed terminals and adopt them through OMP-owned settled restart, preserving the conversation, working directory, profile and recovery slot.
- Show each instance's running native version, installed version and update state in native and in-OMP lists.
- Refuse missing, unusable or changed replacement images explicitly, with bounded version checks and no automatic relaunch loop.

## 0.15.0 - 2026-10-26

### Added

- Show each online instance's loaded Send Context version and routing protocol in `ompi control list` and `/ompi list`, with structured metadata under `data.sendContext` in JSON.
- Keep missing, stale, unsafe, or older plugin metadata explicitly unknown. Version queries neither change context routing nor expose private bridge tokens.

## 0.14.0 - 2026-10-23

### Changed

- Replace the native `ompi` wrapper as well as OMP for every restart target, including explicit IDs/prefixes and `all` on both command surfaces. After installing an update, one scoped batch can adopt the installed wrapper while preserving each conversation, cwd, profile and recovery slot.
- Refuse unsupported launchers before shutdown instead of silently restarting only OMP; supported peers in the same batch still restart independently.

## 0.13.0 - 2026-10-23

### Added

- Restart a terminal using the short instance ID shown in its OMP status line or an instance list: `ompi control restart PREFIX` and `/ompi restart PREFIX` accept unique lowercase hexadecimal prefixes within the selected profile/config scope.
- Refuse ambiguous prefixes without restarting any instance; use a longer prefix or full ID to select the intended terminal. Restart requests and completion observation continue using full identities.

## 0.12.0 - 2026-10-22

### Changed

- Keep Bash controller commands under `ompi control …`, leaving ordinary OMP commands and launch options untouched outside that namespace.
- Use flat `/ompi list`, `/ompi restart [ID|all]`, and `/ompi cleanup` commands inside OMP. An omitted restart target selects only the current managed terminal; Bash requires an explicit target.
- Discover controller usage through `help [COMMAND]` and `version`, with contextual actions, restart targets, and saved names rather than repeated metadata flags.
- Migrate managed restore commands to `ompi control restore`; command preparation requires native 0.12.0 or newer. Old controller command spellings and restart selector flags are removed rather than aliased.

### Fixed

- Show advanced completion options only after typing `-`, omit already-used options and conflicting recovery operations, and keep option-value positions free of unrelated flag menus.

## 0.11.0 - 2026-10-22

### Added

- Restart the current managed terminal with `/ompi restart`, replacing the installed native wrapper and reloading OMP while preserving its exact conversation, working directory, configuration, and recovery slot.
- Offer `restart` directly in `/ompi` completion and explain when an older launcher needs a fresh launch before native replacement is available.

## 0.10.1 - 2026-10-21

### Fixed

- Resolve legacy recovery IDs from OMP transcripts whose session header follows a fixed-width title slot, without scanning conversation contents or weakening filesystem checks.
- Re-import snapshots previously read by 0.10.0 to repair false missing-transcript results while preserving older immutable checkpoints.

## 0.10.0 - 2026-10-21

### Added

- Automatically capture recovery membership for managed `ompi` sessions without requiring a name for every terminal.
- Select managed slots in existing terminals, with optional names, bounded checkpoint history, prior-boot preservation, and explicit profile scope.
- Import legacy Resume Helper snapshots as strictly parsed review-only data, preserving originals and exporting scope-anchored manual commands without evaluating shell text.
- Mirror recovery history, checkpoint, import, export, and slot selection on the native and in-OMP command surfaces.

### Fixed

- Recheck the confirmed session snapshot under the restore lock so recovery cannot silently launch a changed conversation.
- Preserve quiet pending capture for not-yet-written transcripts while retaining explicit unsafe-path and ownership failures.
- Keep concurrent checkpoint publication and pruning readable instead of reporting transient missing-file failures.
- Anchor cross-profile selection and portable recovery commands to the selected scope while using the current terminal runtime directory.

## 0.9.3 - 2026-10-20

### Fixed

- Wait quietly for OMP to create a new session's transcript before capturing its restore snapshot, including at startup and graceful exit.
- Keep missing-transcript slots unavailable and invalidate predecessor snapshots without weakening explicit restore or unsafe-path checks.

## 0.9.2 - 2026-10-20

### Changed

- Let a matching explicit OMP exit intent suppress a pending controlled-restart handoff; OMP still owns graceful settlement and teardown.

## 0.9.1 - 2026-10-19

### Fixed

- Retain a fresh persistent session's restart request while its first response has not yet materialized a transcript, then request OMP-owned settled shutdown without replaying the request or startup prompt.
- Explain first-response persistence waits in external and in-OMP restart progress; continue refusing ephemeral sessions and invalid transcript paths.

## 0.9.0 - 2026-10-19

### Added

- Save named wrapper slots and restore their current exact session and working directory from an explicit shell menu after terminal recreation.
- Mirror named save/list/restore preparation inside OMP, with profile-scoped saved-name completion on both command surfaces.
- Keep private recovery snapshots outside runtime discovery state; refuse live launcher/OMP ownership and concurrent restores without moving transcripts or replaying startup prompts.

### Documentation

- Audit OMP 18.12.2 public lifecycle and extension-flag contracts; retain the wrapper responsibilities whose supported upstream replacements remain unavailable.

## 0.8.1 - 2026-10-16

### Fixed

- Preserve existing `omp` Bash completion registrations when lazy-loading its command catalog; keep the package-owned `ompi` completion in the standard autoload directory.
- Retain project/session context on failed restart requests in both clients.
- Keep long project-name endings and repeated-directory session identities visible in native restart progress; explain safe settlement waits and explicit stale-record cleanup without changing lifecycle ownership.

## 0.8.0 - 2026-10-15

### Added

- Ship Bash completion in the Ubuntu package at `/usr/share/bash-completion/completions/ompi`, with the standard completion framework as a package dependency.
- Discover instance-control actions and their supported flags with Tab; preserve ordinary OMP command and launch-option completion by reusing the installed OMP-generated catalog.

## 0.7.0 - 2026-10-15

### Added

- Explicit `ompi instances cleanup` and `/ompi instances cleanup` retire legacy registrations only after positive owner absence and missing/refused endpoint checks, with private file and unchanged-identity safeguards.
- Report per-record removed, preserved, and failed outcomes; support existing profile/JSON options and fresh OMP action/profile autocomplete without adding control flags.

### Safety

- Preserve live/reused PIDs, uncertain owners, responsive endpoints, unsafe or changed files, and socket-only artifacts. Discovery stays read-only; package installation does not sweep runtime state.

### Development

- Align transport and cleanup command regressions with the shared test naming and Arrange/Act/Assert baseline.

## 0.6.0 - 2026-10-15

### Added

- Animate each pending restart with semantic colors, elapsed time, outcome counts, and an explicit settlement/cancellation explanation.
- Keep terminal progress live through resize and long Unicode paths; prioritize pending targets and disclose hidden rows when the snapshot exceeds the viewport. Honor `NO_COLOR` without disabling animation.
- Remove only a reaped child's token-bound, unchanged registrations and sockets, including after abnormal exit and across native same-PID restarts.

### Changed

- Compact CLI and OMP listings to short display IDs, current states, project-path tails, and concise connection failures. Keep full identifiers, paths, history, and raw errors in JSON.
- Explain partial failures without implying that reachable instances failed. Preserve nonzero failure exits, read-only discovery, and plain transition-only redirected output.

## 0.5.3 - 2026-10-14

### Added

- `dev sign` selects and signs the current prepared source upload with the existing maintainer key and local GPG prompting, without rebuilding, uploading, or forcing new signatures.
- `dev package` prepares tracked-only source uploads; `dev package binary` builds local binary packages. Outputs stay under ignored `build/debian/`, temporary staging is removed, and existing artifacts cannot be overwritten.

### Fixed

- Provide a repository-local `./bin/dev` entrypoint so development commands work outside OMP's injected PATH; local direnv setup can expose it as `dev`.

## 0.5.2 - 2026-10-14

### Fixed

- Complete configured profile names in spaced and inline `/ompi instances --profile` options, including default listing without an explicit action.
- Keep profile candidates within the active configuration root and preserve action, option, and live instance-ID autocomplete.

## 0.5.1 - 2026-10-14

### Fixed

- Keep Linux takeover file/permission checks, executable discovery, environment handling, and shell command construction in `linux/`; keep public host session capture/revalidation in `omp/`.
- Group the Linux takeover behavior tests under `test/linux/` and align affected test names with the shared verification baseline without changing their assertions.

## 0.5.0 - 2026-10-14

### Added

- `/ompi take-over` prepares a safely quoted manual resume command for a plain-OMP session, shows it in a copy-and-confirm dialog, and requests OMP-owned graceful exit.
- Preserve the exact saved transcript, current working directory, profile, configuration root, default agent-directory override, and runtime scope. Save preparation as session metadata without starting a model turn.
- Refuse missing/empty/ephemeral transcripts, unsafe command values, unavailable native executables, and already wrapped sessions; revalidate after confirmation so a session switch cannot shut down the wrong conversation.

### Limits

- Relaunch requires one manual shell paste after OMP exits. No automatic handoff, process killing, terminal-input injection, or original startup-argument replay.

## 0.4.0 - 2026-10-14

### Changed

- Replace `/instances` with `/ompi instances`, automatically loaded by the Ubuntu wrapper and installable through the public OMP plugin manager for ordinary-OMP peer control.
- Mirror default listing, restart, help/version, and five control options inside and outside OMP: `--all`, `--instance`, `--profile`, `--json`, and `--no-wait`. Remove control-command `--cwd` and `--timeout`; ordinary OMP launch arguments are unchanged.
- Wait for verified peer relaunch with in-OMP progress and cancellable observation. Self-selected snapshots return accepted/pending without waiting on their own shutdown.
- Complete actions/options and full online instance IDs with profile-scoped caches.

### Fixed

- Claim one adapter binding through the public host event bus when installed and injected paths resolve to the same extension; avoid duplicate endpoints and self-wait deadlocks.
- Match Ctrl-C through public in-memory keybindings, including extended terminal encodings, without changing user keybindings.
- Preserve empty and repeated profile-option semantics between native and in-OMP controls.

## 0.3.0 - 2026-10-14

### Changed

- Wait for verified relaunch by default in external `ompi instances restart`, with per-instance terminal progress and transition-only output when redirected.
- Add explicit `--no-wait` acknowledgement-only behavior and optional `--timeout DURATION`; JSON returns final completion results unless `--no-wait` is selected.
- Keep in-session `/instances restart` request-only to avoid waiting on its own shutdown.

### Fixed

- Stop displaying omitted restart-acknowledgement capabilities as `launcher=unmanaged canRestart=false`.
- Treat closing status connections and endpoint gaps as transient restart phases; require matching operation and previous-instance metadata from a live replacement before reporting success.
- Cancel blocked status probes when observation is interrupted. Ctrl-C and timeout leave accepted OMP requests intact.

## 0.2.0 - 2026-10-09

### Changed

- Replace the Node.js launcher with the statically linked Go `ompi` executable. Bare `ompi` launches OMP; standard arguments, subcommands, help/version, and noninteractive invocations pass through.
- Move external instance control to `ompi instances list|restart`; retain the participating instance's `/instances` command. Remove the old npm executable and explicit `launch` interface.
- Package the executable and public-API OMP adapter as a native Ubuntu Resolute package using its own dedicated `ppa:klondikemarlen/omp-instance-control` archive. The executable requires neither Node.js nor a separate plugin installation.
- Document per-feature ownership and removal criteria as supported OMP lifecycle and instance-control APIs arrive upstream.

### Safety

- Preserve current-session/cwd resume, fresh launch identities, profile/config-root boundaries, duplicate-request coalescing, and truthful request outcomes across the native cutover.
- Refuse controlled restart when extension flag arity is ambiguous or an extension shadows a built-in option used by the launch; the original OMP invocation still passes through.
- Check parsed extension-flag metadata through one documented read-only private OMP compatibility boundary. Missing metadata fails closed; lifecycle actions remain on public APIs.
- Retain literal flag-valued strings during restart path normalization and apply the protocol's UTF-16 identifier bound to restart handoffs.
- Preserve nullable and absent response fields in native CLI JSON rather than synthesizing capabilities.
- Keep generated adapter/resume arguments unshadowable, use the child's process cwd for relaunch, and refuse incomplete or ambiguously flag-shaped spaced string values.
- Preserve reserved management-command rejection across profile bootstrap.

## 0.1.1 - 2026-10-09

### Fixed

- Run the installed CLI through npm bin symlinks instead of silently returning without executing a command.

## 0.1.0 - 2026-10-09

### Added

- Linux/Ubuntu launcher that requests OMP-owned graceful shutdown and resumes the current persisted session in the same terminal after successful exit.
- Profile/config-root-scoped private Unix-socket discovery, per-launch identities, one-target restart, and explicit snapshot broadcast.
- Shared external CLI and `/instances` commands with accepted, failed, unreachable, unknown, and completed-after-relaunch metadata.
- One-shot validated handoffs, duplicate-request coalescing, and launch-configuration retention without replaying the initial prompt.
- Ordered metadata writes and shutdown admission guards so late agent events cannot recreate removed endpoints.
- Safe discovery during concurrent instance exits, unknown outcomes for invalid acknowledgements, literal startup-message boundaries, and retained relative agent-directory overrides.
- Deterministic protocol, filesystem, transport, selection, launcher, and teardown-race behavior checks.

### Limits

- Participating terminals must use the launcher; unwrapped or non-persisted sessions cannot restart/resume through this helper.
- Resource-only reload, automatic package upgrades, macOS, and Windows are not implemented.
- OMP 18.8.7 is the initial verification target; the upstream host lifecycle request remains tracked in [can1357/oh-my-pi#6458](https://github.com/can1357/oh-my-pi/issues/6458).
