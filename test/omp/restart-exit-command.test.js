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
      for (let index = 0; index < 13; index += 1) {
        const peerId = index.toString(16).padStart(32, "a")
        const replacementId = index.toString(16).padStart(32, "b")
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
      assert.equal(rows.filter((row) => row.status === "restarted").length, 13)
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
  "a missing peer without an exit receipt stays pending until slash observation is cancelled",
  { timeout: 3000 },
  async (t) => {
    const fixture = await createFixture()
    try {
      const ctx = createContext(fixture.cwd)
      const scope = getScope({
        cwd: ctx.cwd,
      })
      const transport = await createTransport(scope)
      const peerId = "e".repeat(32)
      await fixture.addPeer(scope, peerId, ctx.cwd, {
        onRestart: () => transport.removeRecord(peerId),
      })
      const ui = createCommand(ctx)
      let cancel
      ctx.ui.onTerminalInput = (handler) => {
        cancel = () => handler("\u0003")
        t.signal.addEventListener("abort", cancel)
        return () => t.signal.removeEventListener("abort", cancel)
      }
      ctx.ui.setWidget = (_key, frame) => {
        if (frame?.[0].includes("1 restarting")) cancel()
      }

      await ui.command.handler("restart all --json", ctx)

      const rows = JSON.parse(ui.notifications[0].message)
      assert.deepEqual(
        rows.map(({ instanceId, status }) => [instanceId, status]),
        [[peerId, "restarting"]]
      )
    } finally {
      await fixture.close()
    }
  }
)
