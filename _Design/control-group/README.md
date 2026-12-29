# One Private ompi Control Group

Design proposal for [#196](https://github.com/klondikemarlen/omp-instance-control/issues/196), **not shipped behavior**. Today [ompi](../../README.md) controls one local scope. The proposed change makes the group the default for live controls. You would add profiles once, not pair every terminal. No group names, remote flags or third command to manage a roster.

## What Changes for the Operator

- Run `ompi control add` on both sides. Review exactly which profiles will gain control of one another. Once approved, current and future managed sessions participate, including after reboot. A profile with no links works as it does today.
- `ompi control list` shows members by machine, account and profile, even with zero sessions. Distinguish **online, empty** from **unreachable**. The shell, `/ompi`, JSON and completion see the same authorized scope. `--profile` selects the local starting profile, not a way around enrollment.
- Every member can list, send, steer and restart across the group. `restart all` includes every location, including in existing scripts. Show that consequence before approval. Bare `/ompi restart` still means this terminal. File cleanup, restore and recovery stay local.
- Run `ompi control remove` to revoke another profile or select yourself to leave. Removing a profile does not stop its local sessions.

![Two groups on a desktop and laptop merge into one group with eleven sessions.](merge.png)

[Edit the merge diagram](merge.mmd)

## Who Can Do What

**Profiles operate sessions.** Give each enrollment its own key pair. Bind the public key to a host, Linux account and [OMP scope](../../protocol/README.md), including the config root and effective agent directory. Keep paths local. Require the original enrollment credential, not just a matching path, UID or name. Never regenerate a missing credential under an existing membership. A recreated profile needs fresh approval; a copied private credential is a compromise, not something a name check can detect.

**People change membership.** An agent with a shell can act as its Linux user. Assume it can request every live control that user can, including steering a tool-using agent. It must not be able to approve a merge, change the trusted service or replace a membership file. Neither membership nor messages confer shell, transcript or approval APIs. Enroll only accounts under your exclusive control. Root compromise, control of the trusted approval surface and deliberate forwarding by a trusted member are outside this boundary.

**One private service decides membership.** Run it independently of OMP, under a separate service account with protected keys and durable state. It can host isolated records for the two local profiles before they merge. Each group has one opaque ID, one authoritative membership revision and one home service. The service is trusted with routing, live metadata and message contents. It is not a cloud account, public directory or another OMP session. Removing a profile on the home computer does not remove the service.

Do not require a running service for an unlinked installation. On first `add`, the protected service creates a pending identity for the local profile. Verify the actual local binding on its trusted screen before releasing a card. Keep enrollment and the home pin outside agent-writable configuration. Neither a missing local file nor a newly issued profile key can reset a linked group. Discard an abandoned first enrollment without changing the existing local scope.

This trades availability for reliable removal. Separate peer allowlists let two disconnected peers keep using yesterday's permissions. As with [online authorization checks (RFC 7662, Section 4)](https://www.rfc-editor.org/rfc/rfc7662.txt), caching a positive answer creates a revocation window. Route cross-profile operations through the home service, with no direct fallback or reusable permission. Do not add consensus, a shared group password or a new cryptographic handshake.

## Add on One Screen

![Exchange public cards across desktop switches, check both fingerprints and approve the same proposed membership twice or stop.](add.png)

[Edit the enrollment diagram](add.mmd)

1. **Exchange public cards.** Start `add` in the first account. Carry its card to the second, start `add` there and bring the second card back. A file on media you control works without a shared clipboard. Keep progress across desktop switches. Each card has a one-use proposal identifier and expiry, profile and service public keys, and a private route. No session data, member list or bearer secret. Import only parses data; it never dials, executes a command or prompts the other side.
2. **Verify before disclosure.** Compare the full SHA-256 fingerprints of the profile and service keys against the other side's trusted display or an independent trusted copy, not text beside the imported keys. Each side explicitly permits contact with that exact peer for review. Only then allow the two services to authenticate each other and exchange membership snapshots for the protected reviewers. Check possession of the initiating profile keys too. No live session discovery or control yet. A third party with both cards cannot enter review.
3. **Approve twice.** Each side's protected approval screen shows both source groups, every member's host, account, profile and key fingerprint, the resulting home service and administrator, and the controls granted. Escape untrusted labels; do not hide entries or rely on abbreviated names. The same person can review each side in turn. A single confirmation cannot count for both.
4. **Commit exactly that merge.** Bind each decision to the side, both group IDs and revisions, complete member and key sets, resulting authority, operation ID and expiry. Generate the review from protected state, not CLI prose. Reject duplicates, conflicts, changes, replay, expired decisions or either refusal. Before commit, cancellation leaves both memberships intact. Resume `add` to learn an uncertain decision, not to submit it twice.

### A Human Check Outside the Agent Shell

Proposed Linux baseline: an administrator provisions a system-owned approval surface on a dedicated local virtual console. The wizard directs the operator there; it never collects credentials. The operator opens the trusted console independently, chooses the pending operation and checks the actual details. Use a dedicated, non-caching [PAM authentication](https://man7.org/linux/man-pages/man3/pam_authenticate.3.html) and [account check](https://man7.org/linux/man-pages/man3/pam_acct_mgmt.3.html) for the required operator on each decision. Require a fresh factor unavailable to the agent. Only the protected approver can record a one-use decision with the service. No authorization token returns to the caller.

For a standalone profile require its verified local owner; for an existing group require its designated administrator. Establish this mapping under system policy, never from an imported card. The initiating side's home and administrator survive the merge, explicitly shown to both sides. Any member can initiate a request; none becomes an administrator by joining. Removal requires the group administrator; a profile owner can approve only their own departure without that administrator. No cooperation from the removed profile is required to expel it.

Apply the same protected review to `remove`: show the exact departing key, remaining members and continuing administrator. Bind approval to that action and current revision. Administration belongs to a person, not to a profile key. Leaving with a profile does not transfer or revoke the person's separate administrative role. If the operator no longer trusts that administrator or host, do not rely on removing its profile to secure the group.

This requires system integration, not just a plugin. Prove that the agent cannot read or drive the console, edit the service or policy, supply the factor, reuse a prior grant or substitute another request. If the platform cannot isolate this flow, disable membership changes, not local ompi. A normal terminal prompt, unlocked SSH agent, security-key touch without a trusted review, or [cached polkit authorization](https://polkit.pages.freedesktop.org/polkit/polkit.8.html) is insufficient. Authentication identifies the operator; [transaction authorization](https://cheatsheetseries.owasp.org/cheatsheets/Transaction_Authorization_Cheat_Sheet.html) binds their decision to what they saw.

### One Decision, Even Across Machines

On one machine, use a single durable transaction: compare both revisions, consume both approvals, replace the first membership with the union, advance its revision and retire the second ID. No old group remains active alongside the new one.

For separate homes, use [two-phase commit](https://www.postgresql.org/docs/17/sql-prepare-transaction.html) semantics. The first home coordinates. After both approvals, each home durably prepares the exact change and freezes conflicting writes and cross-profile admission. Commit only after both prepare. Persist the final decision before announcing it. An undecided participant stays frozen until it learns the recorded outcome; timeout is not rollback. On abort discard approvals and unfreeze unchanged groups. Do not report cancellation after commit. This can block during a partition; it avoids two competing authorities.

A retiring home keeps only a protected handoff to the approved successor for returning members. Authenticate to the old pinned home, verify the specific committed transition, then authenticate to the pinned successor. Require current membership there before any access. Never follow an arbitrary redirect. A missing chain or lost authority requires protected recovery and fresh enrollment, not trust on first use or restoring an old roster as current.

## Connections and Removal

Borrow [OpenSSH's public-key fingerprints](https://man.openbsd.org/ssh-keygen.1) and [Syncthing's certificate allowlist](https://docs.syncthing.net/users/security.html), not login keys, shell access, automatic introductions or discovery broadcasts. Use standard TLS 1.3 with mutual certificate verification and exact public-key pins on every profile-to-service and service-to-service connection. Use [Go's TLS library](https://pkg.go.dev/crypto/tls#Config), private trust roots and role checks; disable session resumption and early data for this design. A valid channel proves key possession, not current authorization.

- **Same machine first:** each profile's local bridge connects to a separate service-owned [pathname Unix socket](https://man7.org/linux/man-pages/man7/unix.7.html). Use a short, non-listable protected directory and grant only the intended UID traversal and socket access. Verify kernel peer credentials as an additional local check. Never open the existing private runtime tree to another UID. Only the local bridge talks to its own sessions; the service must not execute as those users or accept arbitrary local socket paths.
- **Across machines:** use explicit private routes, for example over a VPN. No public ompi port, username lookup, discovery scan, SSH server or Tern dependency. A future supported [Tern route](https://docs.stencil.so/tern/guide/remote.html) can carry the same authenticated stream. Attaching a pane or phone never enrolls a profile. Private discovery does not promise to hide traffic or service existence from the OS or network operator.

Serialize removal with admission at the home. On every request, including status, completion and results, check the authenticated caller, recipient and current revision. On removal, advance the revision, deny the old key, invalidate pending proposals and outstanding unsent work, close affected streams and discard stale completion data. Returning bridges must refresh before displaying data. A removed profile returns to standalone operation; rejoining requires a new enrollment. Previously disclosed information cannot be erased.

**Define the race precisely.** Stop new admissions at the removal decision. A receiving bridge must revalidate a specific request with the home immediately before local handoff; never save a grant for later. Track handoffs already authorized until acknowledged or fenced. Show removal as pending for any unresolved handoff rather than promising it could not have reached OMP. A disconnected, idle member needs no acknowledgement. On reconnect discard old work and recheck membership before serving anything. Already accepted work can finish; never replay an unknown outcome.

If the home is unreachable, no cross-profile operation or group change can be authorized, even between two members on the same network. Show **membership unavailable**. Keep local sessions and explicit local controls usable. Never silently reinterpret group `all` as local success. An offline operator may disconnect locally, but `remove` must not claim group revocation until the home records it. If the home itself is compromised, isolate it and enroll afresh under a trusted authority.

## Restart the Whole Group

![A batch restarts eight desktop and three laptop sessions. A separate unreachable member makes the result incomplete.](restart-all.png)

[Edit the restart diagram](restart-all.mmd)

The home takes one membership snapshot and gathers each reachable profile's launch snapshot once. Deduplicate by enrolled profile key and full launch ID, not PID, route or title. Resolve prefixes across the group, including stale registrations. Reject ambiguous or incomplete prefix lookups. Bind addressed work to the selected launch and conversation generation; the receiver rejects switches, replacements and unsupported peers rather than retargeting. Keep `send` and `steer` as distinct [peer deliveries](../../protocol/README.md), never broadcasts or user instructions.

The service owns batch observation outside every restarting terminal. Bind each target to the batch, original launch and accepted operation ID. Recheck authorization before dispatch; never add later arrivals or redispatch to a replacement. Keep only protected correlation and outcome records across disconnects, not queued commands. The external CLI follows progress; a restarting slash caller need not wait on itself. Show the latest batch in `list` after reattachment. Lost evidence means unknown, not a retry.

Count a restart only on a fresh live identity confirming the original launch and operation. Count a confirmed explicit exit separately. Show refusals, pending work and unreachable members even if their session count is unknown. Ordinary restart waits for OMP settlement without escalation. Only explicit trailing `now` requests [emergency restart](../Restart-Now.md); only the owning launcher may interrupt its verified child. Neither service nor controller signals a discovered PID.

## Proof Required Before Shipping

1. In isolated Linux accounts, complete enrollment on one screen, reboot, then list, complete, send, steer and restart from both sides. Verify a third account with both public cards learns no roster. Try agent-only approval, cancellation, a substituted key and replay of a prior approval. None changes membership.
2. Merge populated groups. Change one membership during review, then disconnect between prepare and decision. Verify stale approvals fail and recovery yields exactly one decision. Remove an online and an offline member, partition the home, reconnect with old credentials and race a removal against delivery. Verify no stale admission, false completion or silent rejoin. Exercise self-removal.
3. With eight plus three sessions, check eleven unique replacements, original conversations, directories, profiles and available models. Repeat with an unreachable member, a duplicate route, a switched conversation, a restarting observer and an explicit `all now`. Check incomplete reporting and no duplicate actions. These are acceptance scenarios, not claims of runtime verification.

## Maintaining the Diagrams

From this directory, render each `.mmd` with [Mermaid CLI](https://github.com/mermaid-js/mermaid-cli) 12.2.0: `mmdc -i merge.mmd -o merge.png -s 2` and likewise for `add` and `restart-all`. Review the PNGs alongside their sources and commit each pair together.
