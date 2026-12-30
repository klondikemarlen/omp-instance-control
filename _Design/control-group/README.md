# One Private ompi Control Group

Draft for [#196](https://github.com/klondikemarlen/omp-instance-control/issues/196), **not shipped behavior**. Today [ompi](../../README.md) controls one local scope. The proposal lets you pair two profiles once, then control their current and future sessions as one private group. An unpaired profile keeps working locally.

## Pair Two Accounts on One Screen

Suppose you use two Linux accounts on the same desktop. Only one is visible at a time. You can move a file between them but cannot share a clipboard. The same steps work between machines with a private route.

```bash
# A: Export a public card. Transfer it to B.
ompi control identity > a.ompi

# B: Check A's identity, request a connection and save the reply as b.ompi.
ompi control add ~/Downloads/a.ompi

# A: Bring back B's reply. Supply it at the prompt and enter B's short code.
ompi control add forest-silver-ocean-stone-breeze
```

The words in the last command are **B's** fingerprint, shown on B when it saves the reply. If you already have the file, `ompi control add ./b.ompi` works just as well. File names are arbitrary. There is no required export folder, extension, phone, SSH login or shared account.

![A exports a card, B returns a reply and displays a code, and A confirms. Neither group changes until both sides agree.](add.png)

[Edit the pairing diagram](add.mmd)

1. **A exports.** `identity` shows A's stable word name and full key fingerprint at a terminal. Redirecting or piping stdout emits only one versioned public card. Show the words and any diagnostics on stderr, never in the data stream. Each export starts a fresh, expiring offer, not a new identity.
2. **B requests.** `add` reads the offer locally. Check A's identity against the source before choosing **Request connection**. B saves a reply card to a path you choose, without silently overwriting a file. B displays its own words and a one-use code such as `482 791`. Carry the code separately from the file. The request permits review with A alone; it grants no control. B can wait while you switch desktops.
3. **A confirms.** Import the reply, check B's identity, enter the code shown on B and choose **Confirm connection**. Never put the code in command arguments, the card, logs, completion or the conversation. The peers must authenticate each other and confirm the same attempt before exchanging membership details.
4. **Finish the merge.** For two standalone profiles, B's request and A's confirmation are the two decisions. Show both identities, the surviving home and the effect of group-wide controls before each decision. If either group has additional members, these decisions permit **review only**. Both administrators must then review and approve the exact union independently. Keep progress across desktop switches; no simultaneous prompts. Show **Connected** only after one recorded commit.

Before commit, cancellation, expiry, a bad code, a changed key or changed membership leaves both groups intact. A lost reply after submission is different: resume the pending `add` to learn the outcome, not to repeat the merge.

## What Does `add` Look Up?

A word fingerprint is a name for a public key, not a network address. The **card** supplies the full key and a way to reach its owner. There is no public directory to ask who owns a name.

- **`add WORDS`** matches an exact hyphenated fingerprint against unexpired cards already held for pending exchanges in this local profile. Resume a unique match. For a first meeting, ask for the card path and verify that its key produces the supplied words. If several cards match, require explicit selection and verification of the full key and attempt. Never choose the first match.
- **`add PATH`** reads the specified file and derives the words from its key, not its filename. Accept absolute, home-relative and relative paths, including quoted spaces. A bare token in fingerprint form always means words; use `./` to force a path. A missing file, malformed card, unsupported version or mismatch stops before contact. Never reinterpret a failed path as a name.
- Reading a card neither sends a request nor approves one. No scanning Downloads, looking up users, probing the LAN or querying a cloud service. Without an interactive terminal or OMP UI, `add` must stop rather than infer consent. Export works in a pipeline; there is no unattended approval mode.

![The file and words forms converge on one verified card. Missing local data requires a file, never a network search.](lookup.png)

[Edit the lookup diagram](lookup.mmd)

### The Same Commands Everywhere

| Entry Point                    | Export                           | Pair                                                | Revoke or Leave       |
| ------------------------------ | -------------------------------- | --------------------------------------------------- | --------------------- |
| Native shell                   | `ompi control identity > a.ompi` | `ompi control add WORDS` or `ompi control add PATH` | `ompi control remove` |
| Managed `ompi` terminal        | `/ompi identity`                 | `/ompi add WORDS` or `/ompi add PATH`               | `/ompi remove`        |
| Ordinary `omp` with the plugin | `/ompi identity`                 | `/ompi add WORDS` or `/ompi add PATH`               | `/ompi remove`        |

In OMP, `identity` shows the same name and offers **Save card**. Use a local file prompt, not shell redirection or shell evaluation. Either UI can resume an exchange started in the other for the same profile. An unwrapped controller does not become a managed target. A plugin missing required local pairing support must explain the prerequisite without creating a second identity.

Expose the same grammar in help, Bash completion and slash completion. Complete `identity`, `add` and `remove` in the action position. After `add`, suggest only local pending fingerprints and file paths, never remote candidates or codes. Stop after one operand. Completion must not create keys, export cards, dial peers or change membership. An agent invoking the binary gets the same rules. If an agent tool offers a shortcut, it may prepare the command for review, not confirm it.

## What Joining Changes

- `ompi control list` doubles as the membership view. Use word names to distinguish profiles, even with zero sessions. Distinguish **online, empty** from **unreachable**. JSON, targeting and completion use the same authorized scope. `--profile` selects the local starting profile, not a way around enrollment.
- Every member can list, send, steer and restart across the group, including after reboot. `restart all` includes every location, even in existing scripts. Bare `/ompi restart` still means this terminal. File cleanup, restore and recovery stay local.
- `ompi control remove` lets the administrator revoke another profile, even offline, or an owner select their own profile to leave. Confirm the exact key, remaining members and continuing administrator. No cooperation from the removed profile is required. Its local sessions keep running.

![Two groups on a desktop and laptop merge into one group with eleven sessions.](merge.png)

[Edit the merge diagram](merge.mmd)

## Identity and Trust

**Trust the participating computers and accounts.** Protect against outsiders, copied cards and unintended enrollment. Only pair accounts you control. An ordinary local confirmation is a decision by that account, not proof that a human rather than a program made it. Software with the same privileges can use its keys or alter its state. A compromised host is outside this model. No privileged approval console, phone or separate system authentication is required.

**One key pair per profile.** Bind a dedicated identity to the local account and [OMP scope](../../protocol/README.md), including config root and effective agent directory. Keep private keys and local bindings private. The public key determines a stable, human-readable word name, inspired by [Bitwarden's fingerprint phrase](https://bitwarden.com/help/fingerprint-phrase/). The name survives route changes and reboots. No custom device name is needed. A missing or replaced key or recreated profile requires fresh enrollment.

**Cards introduce; they do not authorize.** Use [SSH-style key pinning](https://man.openbsd.org/ssh-keygen.1), not SSH login keys or edits to `authorized_keys`. Include the protocol version, public profile and service keys, private route, one-use offer ID and expiry. A reply binds its own details to the exact original offer. Authenticate card contents and verify possession of the corresponding private keys. Never include usernames, hostnames, profile names, paths, membership information, transcripts, session data, private keys or bearer credentials. A network route can reveal a private IP address and port; transfer cards privately. Encoding does not hide that information.

**Check the other end.** On both sides use an authenticated file transfer or independently compare the full key fingerprints with the originating display. A signature by a key inside the same file cannot establish whose key it is. The words aid recognition; neither they nor the short code replace verification. Bind the code check to both keys and this attempt, limit guesses and expire it after use or failure. Do not disclose a roster to anyone who merely holds both files. Keep handshake mechanics behind `add`; require a reviewed pairing protocol before implementation, not a custom cryptographic construction.

**Session control is not administration.** `send` and `steer` can wake a tool-using agent but convey peer context, not user authority. Membership provides no shell, transcript, tool approval or enrollment API for other profiles. Each standalone owner approves for that profile. In an existing group only its administrator approves a merge. The original offer's home and administrator survive; joining does not transfer administration. Leaving with a profile does not silently transfer the separate administrator role.

## One Membership Decision

Keep one authoritative roster, revision and private home service per group, separate from restarting OMP sessions. The service routes live metadata and messages. It needs no public directory or root privileges. Unlinked local use needs no service.

Each side records its own group revision privately when exporting. The initial decisions authorize only the two named keys with A as home and administrator. After authentication, check that each side is still at its recorded revision and contains just that one profile with its owner as administrator. If the membership changed, stop. If either side was already a larger group or has a different administrator, require the extra review. Bind the final approvals to the same attempt, source group IDs and revisions, complete key sets, resulting home, administrator and expiry.

For larger groups, display both complete memberships by word name and full fingerprint, including offline members, and the resulting authority. Never trust imported display text. Allow no live session discovery or commands until commit.

When one service owns both groups, use a single durable transaction: compare both revisions, consume both approvals, replace the first membership with the union, advance its revision and retire the second ID. No old group remains active alongside the new one.

For separate homes, use [two-phase commit](https://www.postgresql.org/docs/17/sql-prepare-transaction.html) semantics. The first home coordinates. After both approvals, each home durably prepares the exact change and freezes conflicting writes and cross-profile admission. Commit only after both prepare. Persist the final decision before announcing it. An undecided participant stays frozen until it learns the recorded outcome; timeout is not rollback. On abort discard approvals and unfreeze unchanged groups. Do not report cancellation after commit. This can block during a partition; it avoids two competing authorities.

A retiring home keeps only a protected handoff to the approved successor for returning members. Authenticate to the old pinned home, verify the specific committed transition, then authenticate to the pinned successor. Require current membership there before any access. Never follow an arbitrary redirect. A missing chain or lost authority requires protected recovery and fresh enrollment, not trust on first use or restoring an old roster as current.

## Connections and Removal

![Loopback, private networking and a possible Tern tunnel all lead to the same key and membership checks before local delivery.](routes.png)

[Edit the route diagram](routes.mmd)

Use the same authenticated control protocol over a private byte stream. Start with TLS 1.3 over loopback TCP between accounts on one computer. Across machines, bind only to an explicitly selected private address, for example on a LAN, Tailscale or Meshnet. Default to loopback, never a wildcard or public listener. Show the selected route before export. Reject unapproved routes before dialing; a card is data, not a command or an arbitrary forwarding instruction. A private network provides reachability, not permission. A future supported [Tern tunnel](https://docs.stencil.so/tern/guide/remote.html) could carry the same stream without changing identity. Tern setup and terminal restoration are separate work.

Use [standard mutual TLS](https://pkg.go.dev/crypto/tls#Config) and exact key pins, with role checks and no session resumption or early data. Preserve existing per-user Unix sockets; only a profile's own bridge talks to its local instances. A listening port may be observable. Do not advertise presence, accept unsolicited invitations or disclose membership to an unverified peer. Check current membership at the home for every operation: [cached authorization](https://www.rfc-editor.org/rfc/rfc7662.txt) would let removed peers keep using old permissions.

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

1. Pair isolated Linux accounts on one screen. Exchange cards between the shell, managed OMP and plugin-only OMP. Check redirected output, save prompts and both `add` forms, including a quoted path, a word-shaped filename, missing and ambiguous matches, and no network lookup. Check help and real completion keystrokes at valid and invalid positions. Reboot, then list, complete, send, steer and restart from either side.
2. Give a third account both cards. Verify it learns no roster and cannot act. Try a substituted key, wrong code, stale response, expired offer, one-sided approval, cancellation and replay. None changes membership. Repeat over a private network and verify that switching routes does not replace a pinned identity.
3. Merge populated groups. Change one membership during review, then disconnect between prepare and decision. Verify stale approvals fail and recovery yields exactly one decision. Remove an online and an offline member, partition the home, reconnect with old credentials and race a removal against delivery. Verify no stale admission, false completion or silent rejoin. Exercise self-removal.
4. With eight plus three sessions, check eleven unique replacements, original conversations, directories, profiles and available models. Repeat with an unreachable member, a duplicate route, a switched conversation, a restarting observer and an explicit `all now`. Check incomplete reporting and no duplicate actions. These are acceptance scenarios, not claims of runtime verification.

## Maintaining the Diagrams

From this directory, render each `.mmd` with [Mermaid CLI](https://github.com/mermaid-js/mermaid-cli) 12.2.0. Review the PNGs alongside their sources and commit each pair together.

```bash
for diagram in add lookup merge routes restart-all; do
  mmdc -i "$diagram.mmd" -o "$diagram.png" -s 2
done
```
