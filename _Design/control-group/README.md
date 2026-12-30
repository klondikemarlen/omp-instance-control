# One Private ompi Control Group

Pair OMP profiles once, then control their current and future participating sessions as one private group. Each profile starts alone; unpaired profiles keep working locally. There is no initialization command, group picker or remote mode. This guide describes the design implemented in [ompi 6.0.0](https://github.com/klondikemarlen/omp-instance-control/pull/208).

## Pair Two Accounts on One Screen

Only one desktop has to be visible at a time. The same exchange works between Linux accounts on one computer and between computers with a private network route.

```bash
# A: Export a public card and transfer it privately to B.
ompi control identity > a.ompi

# B: Verify A, request the connection and save the reply as b.ompi.
ompi control join ./a.ompi

# A: Use the reply and enter B's separate one-use code when prompted.
ompi control join ./b.ompi
```

A can instead run `ompi control join forest-silver-ocean-stone-breeze` with B's actual word fingerprint. Neither a shared clipboard nor simultaneous prompts are needed.

![A exports a card, B requests the connection and saves a reply, and A verifies B and enters the code. Populated groups require A's full review followed by B's approval.](join.png)

[Edit the pairing diagram](join.mmd)

1. **A exports.** `identity` shows A's stable word fingerprint and full key fingerprint. Redirecting stdout exports a fresh, expiring public card, not a new identity. Transfer the card privately to B.
2. **B requests.** `join` reads A's card. Verify A, review the effect and choose to request the connection. Save B's reply card, note B's words and carry the one-use code separately from the file. No roster or control is granted by the request.
3. **A confirms.** Back on A, join using B's reply file or B's actual words. Verify B, enter the code interactively and confirm. Keep the code out of arguments, cards, logs, completion and transcripts.
4. **Finish the merge.** For standalone profiles, B's request and A's confirmation are the two approvals. For populated groups, the first decisions authenticate the exchange. A then reviews and approves the full resulting membership, including offline members, A's surviving home and administrator. Back on B, run `ompi control join A-WORDS` with A's actual words to resume the pending exchange. B reviews and approves the same result. No live roster or control is available to the other group until commit.

Cancellation before commit leaves both groups intact. A changed key, wrong code, expired attempt or changed membership cannot approve the merge. If a final response is lost, resume the pending exchange to find the recorded outcome, not to submit a second merge.

## What Does `join` Look Up?

A word fingerprint names a public key, not a network address. A card carries the full key and the private route.

- **`join WORDS`** matches an exact fingerprint against this profile's local, unexpired pending exchanges. Resume a unique match. If unknown, supply the card file and check that its key gives the expected words. Do not guess between ambiguous matches; select the intended exchange by its card and check the full key.
- **`join PATH`** reads exactly the chosen file. Quote paths with spaces in the shell; use `./` for a filename shaped like a word fingerprint. Missing, invalid or mismatched files do not become network lookups. OMP uses a local file prompt, not shell evaluation.
- Reading a card authorizes nothing. There is no public directory, LAN scan or automatic search of local folders. A join requires explicit interactive decisions.

![The file and words forms converge on one verified card. Unknown or ambiguous words require a specific file rather than a network lookup or a guess.](lookup.png)

[Edit the lookup diagram](lookup.mmd)

### The Same Commands Everywhere

| Entry Point                    | Export                           | Pair                                                  | Withdraw My Profile  | Revoke Another Profile      |
| ------------------------------ | -------------------------------- | ----------------------------------------------------- | -------------------- | --------------------------- |
| Native shell                   | `ompi control identity > a.ompi` | `ompi control join WORDS` or `ompi control join PATH` | `ompi control leave` | `ompi control revoke WORDS` |
| Managed `ompi` terminal        | `/ompi identity`                 | `/ompi join WORDS` or `/ompi join PATH`               | `/ompi leave`        | `/ompi revoke WORDS`        |
| Ordinary `omp` with the plugin | `/ompi identity`                 | `/ompi join WORDS` or `/ompi join PATH`               | `/ompi leave`        | `/ompi revoke WORDS`        |

`identity` uses the active profile. In OMP only the home administrator sees the option to export an offer alongside the identity. Other members can inspect their identity without creating an offer. All three entry points operate on the same membership for the same local profile. An unwrapped controller does not become a managed target. `join`, `leave` and `revoke` accept `--profile` to select the local starting profile; it cannot bypass enrollment.

Help and Bash and slash completion use the same verbs. Joining completion uses only local pending fingerprints and file paths; revocation completion uses only authorized member names when available. Help and completion do not create identities, contact unknown peers or change membership. They never suggest a code.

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

**Cards introduce; they do not authorize.** Cards carry versioned public keys, a private route and expiring exchange details. They carry no usernames, hostnames, profile names, paths, session data, roster, private keys or code. A private IP address and port can still reveal network details; transfer cards privately. Authenticate the exchange and verify possession of the exact pinned keys. Verify full fingerprints over trusted transfer or by independent comparison. Words, the one-use code and possession of both cards are not membership credentials.

## One Membership Decision

The home service runs independently of OMP sessions and owns the authoritative roster and revision. A's home coordinates the merge. Approvals are bound to the exchange and both exact membership revisions. For populated groups, both administrators approve the same complete union, surviving home and administrator. A roster change during review invalidates the proposal.

After B's home prepares the approved change, it freezes conflicting membership changes and cross-profile admission until it learns A's recorded decision. A commits only against the agreed revisions and records the outcome before reporting it. If there is no confirmed decision, B remains frozen; timeout alone cannot roll back a prepared decision. A recorded abort preserves both groups. A recorded commit leaves only A as the group's live authority.

Recovery uses the homes pinned during the approved exchange. B resolves a prepared decision through A's pinned home, not through a peer's suggested route. Returning members authenticate to their pinned former home to learn the committed handoff, then authenticate to the pinned successor and recheck current membership there. Do not follow an arbitrary redirect or restore an old roster as current. A partition can delay recovery; it cannot create another authority.

## Connections and Withdrawal

![Loopback or explicitly selected private networking reaches the same mutual TLS and membership checks before a profile uses its own private local socket.](routes.png)

[Edit the route diagram](routes.mmd)

Use one protocol over mutual TLS 1.3 with exact profile key pins. The default is loopback TCP. To pair across machines, set `OMPI_CONTROL_ADDRESS` to the local service's private IP address at initial enrollment on each machine. A private network provides reachability, never permission. There is no public listener, public directory, SSH login, cloud account or Tern dependency. A future tunnel could carry the same protocol without becoming an authority.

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

1. Pair two Linux accounts using the shell, managed OMP and plugin-only OMP interchangeably. Exercise both `join` forms, quoted paths, missing and ambiguous matches, real completion and relaunch. Verify a third account with both cards has no roster or live control.
2. Merge populated groups across a private network. Test mismatched identities, stale or replayed replies, wrong codes, unilateral approval, membership changes, cancellation and lost acknowledgements. Verify prepared recovery through the pinned homes produces one recorded decision.
3. Restart eight plus three launches from either side and verify distinct replacements. Repeat with a duplicate route, an unreachable member, an ambiguous ID, a switched conversation, a restarting caller and `all now`.
4. Exercise `leave` and `revoke` separately, including an offline member, an existing connection, an admission race and an unavailable home. Verify local use remains available and no stale access or silent rejoin is possible.

## Maintaining the Diagrams

From this directory, render each source with [Mermaid CLI](https://github.com/mermaid-js/mermaid-cli) 12.2.0. Review the PNGs alongside their sources and commit each pair together.

```bash
for diagram in join lookup merge routes peer-delivery restart-all restart-handoff; do
  mmdc -i "$diagram.mmd" -o "$diagram.png" -s 2
done
```
