# One Private ompi Control Group

Pair OMP profiles once, then control their current and future participating sessions as one private group. Each profile starts alone; unpaired profiles keep working locally. There is no initialization command, group picker or remote mode.

## Pair Two Accounts on One Screen

Use ompi 7 on both sides. Replace `workstation` with the local hostname or `localhost`. No SSH, password, file transfer or code is needed locally. Start from each group's enrolled administrator profile.

For different machines, first configure the [private routes](#connections-and-withdrawal). Both accounts need existing noninteractive OpenSSH access to the other with verified host keys and permission to run the matching `ompi` on the noninteractive SSH `PATH`. This login access is broader than group control. SSH introduces the profiles; it does not carry ongoing traffic.

On workstation, Alice runs `ompi control join bob@workstation` and leaves the command running. Within 15 minutes, Bob runs `ompi control join alice@workstation`, checks the proposed administrator and full membership, and approves in his terminal. Only then does Alice return to her terminal to check and approve the same membership. Keep both commands open until they finish, then check `ompi control list` on each side.

![Both accounts name each other. Bob reviews first, then Alice. Bob prepares the change and Alice records the decision.](join.png)

[Edit the pairing diagram](join.mmd)

## What Does `join` Look Up?

The address selects an account for this introduction, not a lasting identity. For the local hostname or `localhost`, Linux supplies the account IDs on a temporary Unix socket. The socket may be visible to other local users while waiting. It is not a public directory or a network listener. For other hosts, each side uses an existing verified OpenSSH login to the other. No profile is selected from an SSH shell's environment.

![Local kernel credentials or existing SSH access authenticate the account before TLS verifies the profile key.](lookup.png)

[Edit the lookup diagram](lookup.mmd)

### The Same Commands Everywhere

Use `ompi control join USER@HOST` in the shell and `/ompi join USER@HOST` in managed or ordinary OMP. `join`, `leave` and `revoke` accept `--profile` to select the local starting profile. `identity` shows the active profile only. Completion does not enumerate accounts, files or pending requests. Only `revoke` uses member words as a target.

## What Joining Changes

![Separate groups merge into one roster. Profile A's home and its account's administrative authority survive.](merge.png)

[Edit the merge diagram](merge.mmd)

- `ompi control list` shows members and running instances. An online profile with no sessions is not an unreachable profile. Listing, status, JSON, autocomplete, messaging, steering and targeted restart use the authorized group scope. Other accounts and profiles stay out; future launches of a member profile participate.
- Any member can run `ompi control restart all` across the group. Bare `/ompi restart` still refers to this terminal. Cleanup, restore and recovery stay local.
- `leave` permanently withdraws only the current profile; it takes no target. `revoke WORDS` lets the administrator withdraw another member, including an offline member, without that member's cooperation. Confirm the exact departing key and effect. Both keep the departing profile's local ompi and conversations usable. Neither is a temporary disconnect; returning requires fresh mutual approval.
- Profile A's service is the group's home. Administrative authority remains with the account that owns it, separate from A's profile membership. If A's profile leaves, its account still administers the group through that home; leaving does not keep that profile's live member access or select a new administrator.

## Identity and Trust

**Trust participating computers and accounts.** The design protects against outsiders, impersonation and accidental enrollment, not software already running with the owner's privileges. Membership grants no shell, transcripts, tool approval or administrative rights. `send` and `steer` deliver peer context, not user authority.

**One dedicated key per profile.** Bind the key to the local account and [OMP scope](../../protocol/README.md), including the config root and effective agent directory. Keep private keys local. A word fingerprint is derived from the public key and survives restarts. A changed key or recreated profile needs fresh pairing.

**Accounts introduce; profiles authorize.** Exchange public endpoints through the authenticated account connection. Mutual TLS proves possession of the corresponding keys before the administrators review the combined membership. No custom cryptographic challenge, shared password or public key directory is needed. An SSH login allows acting as that account; use it only between machines you trust equally.

## One Membership Decision

The home service runs independently of OMP sessions and owns the authoritative roster and revision. A's home coordinates the merge. Approvals are bound to the exchange and both exact membership revisions. For populated groups, both administrators approve the same complete union, surviving home and administrator. A roster change during review invalidates the proposal.

After B's home prepares the approved change, it freezes conflicting membership changes and cross-profile admission until it learns A's recorded decision. A commits only against the agreed revisions and records the outcome before reporting it. If there is no confirmed decision, B remains frozen; timeout alone cannot roll back a prepared decision. A recorded abort preserves both groups. A recorded commit leaves only A as the group's live authority.

Recovery uses the homes pinned during the approved exchange. B resolves a prepared decision through A's pinned home, not through a peer's suggested route. Returning members authenticate to their pinned former home to learn the committed handoff, then authenticate to the pinned successor and recheck current membership there. Do not follow an arbitrary redirect or restore an old roster as current. A partition can delay recovery; it cannot create another authority.

## Connections and Withdrawal

![Loopback or explicitly selected private networking reaches the same mutual TLS and membership checks before a profile uses its own private local socket.](routes.png)

[Edit the route diagram](routes.mmd)

Use mutual TLS 1.3 with exact profile key pins. The default is loopback TCP. To pair across machines, set `OMPI_CONTROL_ADDRESS` to the local service's private IP address at initial enrollment on each machine. A private network provides reachability, never permission. Ongoing control needs no SSH login, public directory, cloud account or Tern dependency.

Keep per-user Unix sockets private. Profiles use their own scoped local registrations and sockets; no peer dials another account's instance socket. The home checks current membership before cross-profile operations. A receiving bridge authenticates the pinned home and rechecks admission for the specific target and request before handing it to local OMP. There is no generic remote command or socket proxy.

The home records `leave` and `revoke` against current membership and fences stale work. After withdrawal, reconnecting with old state does not regain access. Already accepted work can finish; an unknown delivery is not replayed. If the home cannot verify membership, refuse cross-profile operations, keep local controls available and do not claim a withdrawal completed. Never report a local-only restart as group success.

## Peer Delivery

For a paired profile, the shell and [both slash command entry points](../../omp/command.js) use the [native controller](../../cli/cmd/ompi/main.go). The [group home](../../linux/group/group.go) checks the caller's membership. It asks each profile for its registrations, then [resolves the target](../../linux/group/live.go) across the whole group. If a member cannot answer or the ID matches several launches, the home sends no message.

![The home selects one launch. The receiver checks the request with the home, verifies the local conversation and submits peer context to OMP.](peer-delivery.png)

[Edit the peer delivery diagram](peer-delivery.mmd)

The home issues a separate one-use ticket for each discovery or delivery request. If membership changes before the receiver redeems the ticket, the home refuses it. The receiver reads its own registration again so a session switch cannot redirect the message to a new conversation.

The [receiving adapter](../../omp/index.js) marks the message as peer context, not a user instruction. `send` queues a follow-up; `steer` redirects active work at a supported boundary. **`submitted` means OMP accepted the message**, not that the agent acted on it. If the acknowledgement is lost, check the recipient before resending. The [transcript renderer](../../omp/peer-message.js) shortens only the display: expand the two-line preview to read the rest.

## Restart the Whole Group

![Example: eight desktop and three laptop launches restart, but an unreachable member makes coverage incomplete.](restart-all.png)

[Edit the restart diagram](restart-all.mmd)

The home snapshots current members and participating launches for a batch. Deduplicate by enrolled profile key and full launch ID, not by PID, route or title. Resolve target IDs unambiguously. Bind addressed work to the selected launch and conversation; reject a switched conversation or replaced launch instead of retargeting. Never redispatch an unknown result or include later arrivals in the same batch.

The home observes batch results independently of any restarting caller. A verified replacement must match the original launch and operation. Report unreachable members, refusals, explicit exits and unknown results separately, including if the caller restarts. Honest incomplete coverage matters even when all reachable targets restart.

Ordinary restart preserves OMP settlement, conversation, directory, profile and available model. Only a trailing `now` requests [emergency restart](../Restart-Now.md), and only the owning launcher can interrupt its verified child. Neither the controller nor the group service signals a discovered PID.

### Restart Handoff

Follow one target from an ordinary `restart all`. The [home service](../../linux/group/batch.go) tracks the batch in memory, so the requesting terminal can itself restart. `accepted` means the target has an operation ID, not that it has exited.

![OMP settles work before shutdown. Only a clean exit with a valid handoff lets the launcher resume the conversation. The home checks the replacement's live status.](restart-handoff.png)

[Edit the restart handoff diagram](restart-handoff.mmd)

The [adapter](../../omp/index.js) checks the saved conversation again during shutdown. An explicit exit takes precedence. The [owning launcher](../../linux/launcher.go) consumes a valid handoff once and runs the installed wrapper in the same terminal. The new launch gets a fresh instance ID even if the PID stays the same.

The [restart observer](../../cli/restart_wait.go) matches the previous instance ID and operation ID against live status. The group also checks the original scope, session and working directory. A matching exit receipt means `exited`, not `restarted`. A missing socket alone proves neither. An unknown outcome never triggers a second restart.

## Acceptance Scenarios

[Issue #196](https://github.com/klondikemarlen/omp-instance-control/issues/196) defines the runtime acceptance checks. The diagrams illustrate the design, not test results:

1. Pair two Linux accounts using the shell, managed OMP and plugin-only OMP interchangeably. Exercise reciprocal addresses, missing and mismatched accounts, real completion and relaunch. Verify a third account has no roster or live control.
2. Merge populated groups across a private network. Test mismatched identities, stale or replayed decisions, unilateral approval, membership changes, cancellation and lost acknowledgements. Verify prepared recovery through the pinned homes produces one recorded decision.
3. Restart eight plus three launches from either side and verify distinct replacements. Repeat with a duplicate route, an unreachable member, an ambiguous ID, a switched conversation, a restarting caller and `all now`.
4. Exercise `leave` and `revoke` separately, including an offline member, an existing connection, an admission race and an unavailable home. Verify local use remains available and no stale access or silent rejoin is possible.

## Maintaining the Diagrams

From this directory, render each source with [Mermaid CLI](https://github.com/mermaid-js/mermaid-cli) 12.2.0. Review the PNGs alongside their sources and commit each pair together.

```bash
for diagram in join lookup merge routes peer-delivery restart-all restart-handoff; do
  mmdc -i "$diagram.mmd" -o "$diagram.png" -s 2
done
```
