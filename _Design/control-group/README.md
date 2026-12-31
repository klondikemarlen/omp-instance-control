# One Private ompi Control Group

Pair OMP profiles once, then control their current and future participating sessions as one private group. Each profile starts alone; unpaired profiles keep working locally. This is the ompi 8 design; see the [operator guide](../../README.md#pair-trusted-profiles) for installed versions or [upgrade an existing group](#migration-from-the-home-based-roster).

## Pair Two Accounts on One Screen

Use ompi 8 on both sides. Replace `workstation` with the local hostname or `localhost`; no SSH, password, file transfer or code is needed locally. For different machines, first configure [private routes](../../README.md#pair-trusted-profiles). Both accounts need existing noninteractive OpenSSH access to the other with verified host keys and permission to run the matching `ompi` on the noninteractive SSH `PATH`. SSH introduces the profiles; it does not carry ongoing traffic.

On workstation, Alice runs `ompi control join bob@workstation` and leaves the command running. Within 15 minutes, Bob runs `ompi control join alice@workstation`. For a new pairing he checks and approves the proposed roster, then Alice checks and approves the same roster. Keep both commands open until they finish, then check `ompi control list` on each side.

A fingerprint identifies a profile, not its current permissions. For an existing group, check `list` from a reachable member known to have applied the latest decision. Look for the expected profile with a live session or an `empty` result, not just its name in an unreachable row. Resolve [unconfirmed changes](#one-membership-decision) or a [stale imported roster](#migration-from-the-home-based-roster) before pairing again.

![Both accounts name each other. An already-connected pair succeeds unchanged; otherwise Bob reviews the proposed roster first, then Alice.](join.png)

[Edit the pairing diagram](join.mmd)

## What Does `join` Look Up?

The address selects an account for this introduction, not a profile or a lasting identity. For the local hostname or `localhost`, Linux supplies the account IDs on a temporary Unix socket. The socket may be visible to other local users while waiting. It is not a public directory or a network listener. For other hosts, each side uses an existing verified OpenSSH login to the other. Neither usernames nor an SSH shell's environment select profiles.

![Local kernel credentials or existing SSH access authenticate the account before TLS verifies the profile key.](lookup.png)

[Edit the lookup diagram](lookup.mmd)

### The Same Commands Everywhere

Use `ompi control join USER@HOST` in the shell and `/ompi join USER@HOST` in managed or ordinary OMP. `join`, `leave` and `revoke` accept `--profile` to select the local starting profile. `identity` shows the active profile only. Completion does not enumerate accounts, files or pending requests. Only `revoke` uses member words as a target.

## What Joining Changes

![Two groups prepare one decision. Each profile gains equal rights in the combined group when it applies the committed roster.](merge.png)

[Recover unconfirmed profiles](#one-membership-decision) · [Edit the merge diagram](merge.mmd)

A merge enrolls the full union, not just the two profiles issuing `join`. Only enrolled profiles and their current and future launches are in scope. Every member has the same rights: pair, merge, leave, revoke any other member, and use live controls. There is no special founder or successor. `list` distinguishes an online profile with no sessions from an unreachable one. Bare `/ompi restart` still means this managed terminal; cleanup, restore and recovery stay local.

## Identity and Trust

**Trust participating computers and accounts.** The design protects against outsiders, impersonation and accidental enrollment, not software already running with the owner's privileges. Group rights do not grant shell access, transcript access, tool approval or Unix privileges. `send` and `steer` deliver peer context, not user authority.

**One dedicated key per profile.** Bind the key to the local account and [OMP scope](../../protocol/README.md), including the config root and effective agent directory. Keep private keys local. A word fingerprint is derived from the public key and survives restarts. A changed key or recreated profile needs fresh pairing.

**Accounts introduce; profiles authorize.** Exchange public endpoints through the authenticated account connection. Mutual TLS proves possession of the corresponding keys before the operators review the combined membership. An authenticated reciprocal exchange is required even for the already-connected result. An SSH login allows acting as that account; use it only between machines you trust equally.

## One Membership Decision

Each profile service stores the same roster and revision in steady state. The initiating service coordinates one change, not the group. Each participant must be able to reach it to verify the proposal and recover the decision.

- **Merge:** All services in both groups participate. Only the two operators approve the exchange and the complete union of the reviewed rosters. A changed revision invalidates the proposal.
- **Leave:** Your departing profile coordinates the change. Keep it and every remaining service reachable until they finish.
- **Revoke:** You coordinate the change with all other remaining members. Only the revoked profile may be offline.

A prepared service freezes conflicting membership changes and cross-profile admissions. The coordinator durably records one decision: commit after every required service prepares, or abort. Each prepared peer stays frozen until it retrieves the decision from the pinned coordinator and applies it locally. On commit it installs the new roster; on abort it keeps the old one. A timeout is not evidence of either outcome.

**A missing confirmation is not a rollback.** Do not repeat a join or withdrawal while its outcome is unknown.

`membership changed; run list on each unconfirmed profile` means the change committed but not every profile confirmed it. By contrast, `membership changed; check list before retrying` means a repeat join could not verify the current roster. It does **not** confirm a commit.

1. Restore the initiating service and its private routes. Run `ompi control list` on the initiating profile and, for a join, on the other operator's profile. Seeing the new roster on both sides does not mean every peer has applied it.
2. Run `ompi control list` on each unconfirmed profile to retrieve and apply the decision. **Even a reported preparation failure can leave a peer frozen** if it missed the abort. After a preparation error, lost acknowledgement or incomplete list of affected profiles, run `list` on every profile that could have prepared: both groups for a merge, all members for `leave`, or all except the target for `revoke`.
3. If the decision is pending, keep the initiating service available and check again after the proposal expires. Only that service can abort an expired, undecided change. Verify the resulting membership on each participant before retrying.

When a two-member group dissolves, the remaining profile returns to ordinary local output: only its own sessions, possibly none, with no group error. Check that survivor; a revoked profile need not come online. Local rows accompanied by a `group` entry marked `unreachable` are fallback results, **not** confirmation of withdrawal.

### Migration From the Home-Based Roster

**This is a one-way upgrade.** Before starting ompi 8, check that you trust every existing member to add or revoke others. Starting the upgraded service converts that profile's stored state in place, even if importing the roster then blocks. Reinstalling ompi 7 cannot restore control of a converted profile. Restore the upgraded services and private routes instead.

Upgrade ompi and its adapter on all participating accounts. Run `ompi control list` on the former home first, then on each other enrolled profile (add `--profile NAME` for a named profile). Relaunch OMP sessions to load the new adapter.

**Previously merged groups may need more than the final home.** Each migrating profile starts with its pinned home. Upgrade and wake every service along the chain of former homes, even if a former home has since left the group. Restore the private routes from the importing profiles to those services.

For example, suppose B and C were paired, B prepared a join with A, C still points to B, and **no later membership changes occurred**:

1. Restore the service on A that recorded the decision. Run `ompi control list` on A and make sure B can reach it.
2. Rerun `ompi control list` **on B**, even if it is already running. Verify that B has resolved the pending join: it should show the combined membership on commit or its original membership on abort. If the decision cannot be verified, migration stays blocked. Retrying on C cannot resolve B's pending join.
3. Only then retry `ompi control list` on C. On commit, C needs a route to both B and A. Repeat this order for longer chains, resolving each pending home before its dependents.

If membership changed after a commit, the historical decision tells B where to look, not who still belongs. B and C each follow their own handoffs. Later ompi 7 changes can supersede the proposed union, including revocation. A standalone B does not prove the earlier join failed.

A former home that did not participate in a later ompi 8 withdrawal may still supply a historical roster. A revoked profile can display that roster without regaining access. Check `ompi control list` on a surviving member of that roster that recorded the withdrawal. Restore the revoked profile's route to that member and rerun `list` on the revoked profile. It detaches when it receives a removal notice for its exact revision. Until then, do not use its local view to judge current membership.

Import preserves existing keys and valid enrollment without another approval or reciprocal `join`. Do not edit membership files or re-pair to bypass migration. The old roster format is handled only for migration; ompi 8 does not use the old live-control protocol.

## Connections and Withdrawal

![Loopback or explicitly selected private networking reaches the same mutual TLS and membership checks before a profile uses its own private local socket.](routes.png)

[Edit the route diagram](routes.mmd)

Use mutual TLS 1.3 with exact profile key pins. A private network provides reachability, never permission. Ongoing control needs no SSH login, public directory, cloud account or Tern dependency.

Each profile's service sends its own live requests directly to the selected peers. The receiver authenticates the requesting member and checks the exact roster revision before redeeming a one-use admission bound to that receiver and request. The receiver alone resolves its scoped local registrations and uses its private Unix socket. There is no generic remote command or socket proxy.

Use `ompi control leave` to withdraw your profile or `ompi control revoke WORDS` to remove another member, even one that is offline. Replace `WORDS` with the member's fingerprint from `ompi control list`. Check the [required connections](#one-membership-decision), departing key and remaining members before confirming.

Both commands end membership, not just the connection. Local sessions stay open. Returning requires fresh mutual pairing. A revoked profile cannot regain access with its old roster. Withdrawal blocks new admissions, but already admitted work may finish. If confirmation is missing, [check the decision before retrying](#one-membership-decision).

## Peer Delivery

For a paired profile, the shell and [slash command](../../omp/command.js) use the [native controller](../../cli/cmd/ompi/main.go). The initiating service asks peers for their registrations and [resolves the target](../../linux/group/live.go) across the discovered launches. An unreachable service does not block delivery to another peer; require a full launch ID when coverage is incomplete. Never choose between ambiguous matches.

![The initiating service selects a launch. The receiving service verifies admission and the exact local conversation before OMP receives the peer message.](peer-delivery.png)

[Edit the peer delivery diagram](peer-delivery.mmd)

Discovery and delivery use separate admissions. If the revision changes between discovery and delivery, refuse the request rather than choosing again. The receiver reads its own registration again so a session switch cannot redirect the message to a new conversation.

The [receiving adapter](../../omp/index.js) marks the message as peer context, not a user instruction. `send` queues a follow-up; `steer` redirects active work at a supported boundary. **`submitted` means OMP accepted the message**, not that the agent acted on it. If the acknowledgement is lost, check the recipient before resending. The [transcript renderer](../../omp/peer-message.js) shortens only the display: expand the two-line preview to read the rest.

## Restart the Whole Group

![Example: eight desktop and three laptop launches restart, but an unreachable member makes coverage incomplete.](restart-all.png)

[Edit the restart diagram](restart-all.mmd)

The invoking profile's service snapshots current members and participating launches for a batch. Deduplicate by enrolled profile key and full launch ID, not by PID, route or title. Bind addressed work to the selected launch and conversation; reject a switched conversation or replaced launch instead of retargeting. Never redispatch an unknown result or include later arrivals in the same batch.

In 8.1, if the controller cannot establish membership **before submitting the batch**, it requests only the selected profile's local launches. The warning and nonzero exit indicate missing group coverage, not failure of every launch. This local request has no group batch history. Check the local results and [finish any pending upgrade](#migration-from-the-home-based-roster) before targeting missed launches. Never retry locally after a group request may have been accepted.

Account headings come from admitted discovery. A peer on a private network includes its hostname; a named profile adds `:profile`. An older or unavailable peer can appear under the first two words of its fingerprint. Colliding names get a short key suffix. These labels are not verified identities: use the full fingerprint in `list` for trust decisions and the launch ID for commands.

For group batches, the invoking service observes results independently of any restarting caller. Report unreachable members, refusals, explicit exits and unknown results separately, including if the caller restarts. Honest incomplete coverage matters even when all reachable targets restart.

Ordinary restart preserves OMP settlement, conversation, directory, profile and available model. Only a trailing `now` requests [emergency restart](../Restart-Now.md), and only the owning launcher can interrupt its verified child. Neither the controller nor the group service signals a discovered PID.

### Restart Handoff

Follow one target from an ordinary `restart all`. The [invoking service](../../linux/group/batch.go) tracks the batch in memory, so the requesting terminal can itself restart. `accepted` means the target has an operation ID, not that it has exited.

![OMP settles work before shutdown. Only a clean exit with a valid handoff lets the launcher resume the conversation. The invoking service checks the replacement's live status.](restart-handoff.png)

[Edit the restart handoff diagram](restart-handoff.mmd)

The [adapter](../../omp/index.js) checks the saved conversation again during shutdown. An explicit exit takes precedence. The [owning launcher](../../linux/launcher.go) consumes a valid handoff once and runs the installed wrapper in the same terminal. The new launch gets a fresh instance ID even if the PID stays the same.

The [restart observer](../../cli/restart_wait.go) matches the previous instance ID and operation ID against live status. The group also checks the original scope, session and working directory. A matching exit receipt means `exited`, not `restarted`. A missing socket alone proves neither. An unknown outcome never triggers a second restart.

## Acceptance Scenarios

[Issue #223](https://github.com/klondikemarlen/omp-instance-control/issues/223) defines the ompi 8 acceptance checks. The diagrams illustrate the design, not test results. In isolated accounts, check that an offline founder does not block surviving peers' live controls and can be revoked. An offline service that is not departing blocks a membership change. Distinguish an uncertain live acknowledgement from an unknown membership decision: never replay the live request, but recover a prepared change from the pinned coordinator. Upgrade an already-paired group without re-pairing and check that all members acquire the same rights.

## Maintaining the Diagrams

From this directory, render each source with [Mermaid CLI](https://github.com/mermaid-js/mermaid-cli) 12.2.0. Review the PNGs alongside their sources and commit each pair together.

```bash
for diagram in join lookup merge routes peer-delivery restart-all restart-handoff; do
  mmdc -i "$diagram.mmd" -o "$diagram.png" -s 2
done
```
