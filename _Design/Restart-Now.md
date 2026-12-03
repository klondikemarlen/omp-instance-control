# Emergency Restart: Commands and Completion

Design for [#172](https://github.com/klondikemarlen/omp-instance-control/issues/172). Only an explicit trailing `now` authorizes interruption. Ordinary restart observation has no deadline; emergency observation stops after 30 seconds if a replacement is still unconfirmed. Neither elapsed time nor an automatic update escalates an ordinary restart.

```text
ompi control restart
  ├─ all           ─┬─ Enter → graceful restart of the scoped snapshot
  └─ <instance ID> ─┴─ now   → emergency restart of the selected target(s)

/ompi restart
  ├─ Enter → graceful restart of this managed terminal
  ├─ now   → emergency restart of this managed terminal
  ├─ all           ─┬─ Enter → graceful restart of the scoped snapshot
  └─ <instance ID> ─┴─ now   → emergency restart of the selected target(s)
```

`<instance ID>` means one scoped launch ID or an unambiguous hexadecimal prefix. Both target branches accept either ending. The shell has no implicit current terminal. Scoped discovery and completion must not wait on a stalled child's extension to offer `now` after a target. Tab never initiates a restart.

- Complete `control` → `restart` → `all` or scoped ID in Bash. The slash action starts at `restart` and additionally offers `now` where an omitted target means self.
- After a target, complete `n` to `now`; after `now`, offer no further positional words. Keep `--profile` and `--json` where applicable. Do not offer `--now` or `--no-wait` in the new interface.
- Retire `--no-wait` with the runtime cutover, on both surfaces. Reject its old spelling before dispatch, never as an alias for `now`. A caller running inside a selected session must not wait for its own exit. Return acceptance in that case, not a claim that a replacement is online.

## Acceptance in a Real Terminal

Use disposable managed terminals. Exercise real Tab for a scoped ID, `all`, self, an incomplete `n`, and a completed `now`. Confirm that submitting plain `restart` remains graceful and that unsupported forms have no side effects. For the stalled-plugin scenario, invoke the shell command from a different terminal: a slash handler inside a frozen UI cannot be the escape hatch.

Verify identity, bounded interruption, fixed plugin loading, and one separately submitted continuation. An unsent draft belongs to the editor, not the continuation: verify the full paste and actual image after resuming, never just a chip label. If the latest state was not durable, report that limit without delaying the emergency deadline.
