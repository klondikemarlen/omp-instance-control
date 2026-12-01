import assert from "node:assert/strict"
import test from "node:test"

import { registerPeerMessageRenderer } from "../../omp/peer-message.js"

test("a tab at the terminal edge does not hide the expanded tail", (t) => {
  // Model a wrapper that counts tabs as zero cells, like Bun.wrapAnsi.
  t.after(() => delete globalThis.Bun)
  globalThis.Bun = {
    wrapAnsi(text, width) {
      return text
        .replaceAll("\t", "")
        .match(new RegExp(`.{1,${width}}`, "g"))
        .join("\n")
    },
  }
  let renderer
  registerPeerMessageRenderer({ registerMessageRenderer: (_, render) => (renderer = render) })
  const message = { content: "1234\tTAIL-12345678", details: { delivery: "followUp" } }
  const theme = { fg: (_, text) => text }
  const draw = (expanded) => renderer(message, { expanded }, theme).render(8)
  assert.deepEqual(draw(false), ["Peer · follow-up", "1234   T", "AIL-1234", "…"])
  assert.deepEqual(draw(true), ["Peer · follow-up", "1234   T", "AIL-1234", "5678"])
})
