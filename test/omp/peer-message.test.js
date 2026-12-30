import assert from "node:assert/strict"
import test from "node:test"

import { registerPeerMessageRenderer } from "../../omp/peer-message.js"

function createRenderer() {
  const renderers = new Map()
  registerPeerMessageRenderer({
    registerMessageRenderer: (type, render) => renderers.set(type, render),
  })
  return renderers.get("ompi-peer-message")
}

test("when a tab reaches the terminal edge, expanding the preview reveals the full tail", (t) => {
  // Arrange
  const renderer = createRenderer()
  const message = { content: "1234\tTAIL-12345678", details: { delivery: "followUp" } }
  const theme = { fg: (_, text) => text }
  const previousBun = Object.getOwnPropertyDescriptor(globalThis, "Bun")
  t.after(() => {
    if (previousBun) {
      Object.defineProperty(globalThis, "Bun", previousBun)
    } else {
      delete globalThis.Bun
    }
  })

  // Model a wrapper that counts tabs as zero cells, like Bun.wrapAnsi.
  globalThis.Bun = {
    wrapAnsi(text, width) {
      return text
        .replaceAll("\t", "")
        .match(new RegExp(`.{1,${width}}`, "g"))
        .join("\n")
    },
  }

  // Act
  const preview = renderer(message, { expanded: false }, theme).render(8)
  const expanded = renderer(message, { expanded: true }, theme).render(8)

  // Assert
  assert.deepEqual(preview, ["Peer · follow-up", "1234   T", "AIL-1234", "…"])
  assert.deepEqual(expanded, ["Peer · follow-up", "1234   T", "AIL-1234", "5678"])
})

test("when peer content is not a string, the renderer leaves it to OMP", () => {
  // Arrange
  const renderer = createRenderer()
  const message = { content: [{ type: "text", text: "not a plain string" }] }
  const theme = { fg: (_, text) => text }

  // Act
  const component = renderer(message, { expanded: false }, theme)

  // Assert
  assert.equal(component, undefined)
})
