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
  const message = { content: "1234\tTAIL" }
  const rows = renderer(message, { expanded: true }, { fg: (_, text) => text }).render(8)
  assert.deepEqual(rows.slice(1), ["1234   T", "AIL"])
})
