# Control Protocol

Own the shared request/response semantics, request identifiers, lifecycle actions, and fresh per-launch instance identity. Keep this contract independent of transport and operating-system paths.

Distinguish request acceptance, busy deferral, action completion, and failure. PID alone cannot identify a launch because native POSIX restart can retain it.

`control.go` and the adapter's `index.js` define interoperable version 1: `{version, instanceId, requestId, action}` requests, with `status`, child-only `restart`, explicit native `restart-wrapper`, launcher-owned `restart-now`, and `send` actions. Responses match both identities and contain either `{ok: true, data}` or `{ok: false, error: {code, message}}`. Scope includes config root, profile, and effective agent directory, independently of Linux runtime paths. Go scope hashing preserves the JavaScript field order. See [shared concepts](../CONCEPTS.md).

Ordinary restart sends `restart-wrapper`; child-only `restart` remains interoperable with older clients, not a fallback. Explicit `now` sends `restart-now` only to the native socket named by the scoped record’s `emergencyEndpointId`, with the target’s independent per-binding `instanceId` in the request. Older records have no emergency endpoint. On the child socket, the same action is accepted only as the owning launcher’s session-bound grace request.

`restart-wrapper` requests may carry `nativeTarget: {device, inode, size, modifiedNs}`. All fields are canonical decimal strings: device/inode/size are unsigned 64-bit values and modifiedNs is a signed 64-bit value. Other actions reject a non-null target. A supplied target pins that exact image. An omitted target selects the installed wrapper at native open if the launcher advertised `supportsInstalledWrapperSelection`; otherwise the adapter pins the image at admission. Duplicate requests do not change the first request’s selection. Update observation never dispatches this action.

If the executable check fails after acknowledgement but before shutdown, the original session remains open. Its live status may include `refusedRestartOperationId`, the most recent such refusal. Only a matching operation ID on the original instance ends observation as failed; an absent field or an unrelated refusal is not evidence of failure.

Received response data is read-only. Native CLI JSON preserves the host payload's explicit nulls, absent capability fields, and unknown fields rather than synthesizing values from Go defaults.

Live status may include `sessionTitle`: the current OMP session name, or `null` when unnamed or unavailable. Older adapters omit it. Titles are read from the host for status requests, not stored in registrations or used to resolve message targets.

Live status optionally includes `ompVersion`: the running OMP host version from the public SDK injected into that process. Missing means unknown (including older adapters or hosts without the export). The version is not stored in registrations or inferred from an installed executable, and does not affect restart admission or completion.

Status data may include `sendContext: {version, protocolVersion}` for the loaded Send Context plugin, or `null` when unverified. Its package version and routing protocol are independent of this control protocol's version, OMP, and the native wrapper. An older response without the field stays absent in JSON. Restart admission and completion correlation do not depend on plugin metadata.

Status may also carry `native: {runningVersion, installedVersion, state, message?}`. Installed version is `null` until verified; state distinguishes checking, current, available, and failed observation. `available` means notification only, not accepted restart or applied update. These are executing-launcher and installed-candidate facts, independent of OMP and Send Context versions. Older payloads remain unchanged in JSON.

`canRestart` reports persisted-session readiness and availability of public session/graceful-shutdown APIs. A persistent session may accept a restart while that flag is false because its first response has not materialized the allocated transcript yet. Acceptance does not claim shutdown or completion.

Acknowledgements retain an `operationId`; observers preserve it separately and require live replacement metadata matching that operation and the original instance. OMP owns settlement of active and queued work, and the replacement reopens the saved conversation for input. Restart adds no checkpoint entries or continuation prompts. Received JSON still preserves absent and unknown fields.

`send` requires `message: {text, delivery}` with nonempty text up to 16 KiB in UTF-8 and delivery `followUp` or `steer`. Other actions reject a message payload. The 128 KiB transport frame bound accommodates worst-case JSON escaping of accepted text plus the request envelope. A target is always one full current launch identity on the wire; clients may resolve one unique prefix in their scoped snapshot, never `all` or an automatically selected replacement.

The CLI and slash interface expose delivery as the separate verbs `send` and `steer`. Both use this same wire action and payload; no `steer` wire action or protocol-version change is needed.

The adapter hands a visibly marked agent-attributed custom message to public OMP `sendMessage` with `triggerTurn: true`. OMP owns busy follow-up/steering behavior and idle turn activation. Status reports `canSend` independently of restart persistence/readiness. Successful acknowledgement data is `{state: "submitted", messageId: requestId, delivery}`: submission is not durable receipt, processing, a reply, or task completion. Lost acknowledgements remain unknown and are never automatically replayed. An older receiver rejects the new action. The channel does not authenticate an originating agent identity or turn peer text into user authorization.

Recovery contracts describe persistent managed snapshots, optional name bindings, checkpoint membership, and review-only legacy entries. A checkpoint records which slots belonged to a recovery set; a slot's latest safe snapshot remains authoritative. Legacy entries have no managed owner and cannot be treated as launchable slots. Platform implementations validate private storage and process identities; CLI and host consumers preserve unavailable states rather than falling back to an older conversation.
