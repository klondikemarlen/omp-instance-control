import assert from "node:assert/strict"
import { createHash } from "node:crypto"
import path from "node:path"
import test from "node:test"

import { createTransport, writePrivateJson } from "../../linux/transport.js"
import { getScope } from "../../protocol/index.js"

import { createCommand, createContext, createFixture } from "./command-fixture.js"

test(
  "when one peer explicitly exits during a group restart, slash finishes with thirteen restarts and one exit",
  {
    timeout: 3_000,
  },
  async (t) => {
    // Arrange
    const fixture = await createFixture()
    try {
      const ctx = createContext(fixture.cwd)
      const scope = getScope({
        cwd: ctx.cwd,
      })
      const transport = await createTransport(scope)
      const exitedId = "f".repeat(32)
      const exitedPeer = await fixture.addPeer(scope, exitedId, ctx.cwd, {
        async onRestart(request) {
          const operationId = request.requestId
          // Match the launcher's restartExitPath in linux/restart_exit.go, not the JS reader.
          const digest = createHash("sha256").update(operationId).digest("hex")
          const receipt = path.join(
            transport.directory,
            "restart-exits-v1",
            `${exitedId}-${digest}.json`
          )
          await writePrivateJson(receipt, {
            version: 1,
            scope: scope.id,
            instanceId: exitedId,
            operationId,
          })
          await transport.removeRecord(exitedId)
        },
      })
      const expectedReplacements = new Map()
      for (let index = 0; index < 13; index += 1) {
        const peerId = index.toString(16).padStart(32, "a")
        const replacementId = index.toString(16).padStart(32, "b")
        expectedReplacements.set(peerId, replacementId)
        await fixture.addPeer(scope, peerId, ctx.cwd, {
          async onRestart(request) {
            await fixture.addPeer(scope, replacementId, ctx.cwd, {
              lastRestart: {
                operationId: request.requestId,
                previousInstanceId: peerId,
              },
            })
          },
        })
      }
      const { command, notifications } = createCommand(ctx)
      const widgetFrames = []
      ctx.ui.setWidget = (_key, frame) => widgetFrames.push(frame)
      ctx.ui.onTerminalInput = (handler) => {
        const cancel = () => handler("\u0003")
        t.signal.addEventListener("abort", cancel)
        return () => t.signal.removeEventListener("abort", cancel)
      }

      // Act
      await command.handler("restart all --json", ctx)

      // Assert
      assert.equal(notifications.length, 1)
      assert.equal(notifications[0].level, "info")
      const rows = JSON.parse(notifications[0].message)
      assert.equal(rows.length, 14)
      const restarted = rows.filter((row) => row.status === "restarted")
      assert.equal(restarted.length, 13)
      const replacements = new Map(restarted.map((row) => [row.instanceId, row.data.instanceId]))
      assert.deepEqual(replacements, expectedReplacements)
      const exited = rows.find((row) => row.instanceId === exitedId)
      assert.equal(exited.status, "exited")
      assert.equal(exited.error, undefined)
      assert.deepEqual(
        exitedPeer.requests.map((request) => request.action),
        ["restart-wrapper"]
      )
      assert.equal(widgetFrames.at(-1), undefined)
      const finalFrame = widgetFrames.at(-2)
      assert.match(
        finalFrame[0],
        /^Peer restarts: (13 restarted, 1 exited|1 exited, 13 restarted) \(\d+s\)$/
      )
      assert.ok(finalFrame.some((line) => line.includes(`${exitedId.slice(0, 12)}  Exited`)))
    } finally {
      await fixture.close()
    }
  }
)

test(
  "when a peer disappears without an exit receipt, cancelling observation leaves it pending",
  { timeout: 3_000 },
  async (t) => {
    // Arrange
    const fixture = await createFixture()
    try {
      const ctx = createContext(fixture.cwd)
      const scope = getScope({
        cwd: ctx.cwd,
      })
      const transport = await createTransport(scope)
      const peerId = "e".repeat(32)
      let removed = false
      const peer = await fixture.addPeer(scope, peerId, ctx.cwd, {
        async onRestart() {
          await transport.removeRecord(peerId)
          removed = true
        },
      })

      const ui = createCommand(ctx)
      const restarting = Promise.withResolvers()
      let initialFrame
      let cancel
      ctx.ui.onTerminalInput = (handler) => {
        cancel = () => handler("\u0003")
        t.signal.addEventListener("abort", cancel)
        return () => t.signal.removeEventListener("abort", cancel)
      }
      ctx.ui.setWidget = (_key, frame) => {
        initialFrame ??= frame?.[0]
        if (removed && frame?.[0].includes("1 restarting")) {
          restarting.resolve(frame[0])
        }
      }

      // Act
      const observation = ui.command.handler("restart all --json", ctx)
      const pendingFrame = await Promise.race([restarting.promise, observation])
      const notificationsBeforeCancel = ui.notifications.length
      const cancellation = cancel()
      await observation

      // Assert
      assert.equal(peer.requests.length, 1)
      assert.equal(peer.requests[0].action, "restart-wrapper")
      assert.match(initialFrame, /1 waiting/)
      assert.match(pendingFrame, /1 restarting/)
      assert.equal(notificationsBeforeCancel, 0)
      assert.deepEqual(cancellation, { consume: true })
      const rows = JSON.parse(ui.notifications[0].message)
      assert.equal(rows.length, 1)
      assert.equal(rows[0].instanceId, peerId)
      assert.equal(rows[0].status, "restarting")
      assert.equal(ui.notifications[1].level, "warning")
      assert.match(ui.notifications[1].message, /observation cancelled.*requests remain active/)
    } finally {
      await fixture.close()
    }
  }
)
