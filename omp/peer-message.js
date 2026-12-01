const PEER_ENVELOPE = "Peer message via ompi (not a direct user instruction):\n\n"

export function registerPeerMessageRenderer(pi) {
  pi.registerMessageRenderer("ompi-peer-message", (message, { expanded }, theme) => {
    if (typeof message.content !== "string") return undefined

    const body = message.content.startsWith(PEER_ENVELOPE)
      ? message.content.slice(PEER_ENVELOPE.length)
      : message.content
    const safeBody = body.replaceAll("\t", "   ").replace(
      // eslint-disable-next-line no-control-regex -- Display control bytes literally, preserving line breaks.
      /[\u0000-\u0008\u000b-\u001f\u007f-\u009f]/g,
      (character) => `\\u${character.charCodeAt(0).toString(16).padStart(4, "0")}`
    )
    const delivery = message.details?.delivery
    let label = "Peer"
    if (delivery === "steer") label = "Peer · steering"
    else if (delivery === "followUp") label = "Peer · follow-up"
    const heading = theme.fg("customMessageLabel", label)

    return {
      render(width) {
        const lines = globalThis.Bun.wrapAnsi(safeBody, width, { hard: true, trim: false }).split(
          "\n"
        )
        if (expanded || lines.length <= 2) {
          return [heading, ...lines]
        }

        const more = theme.fg("dim", "…")
        return [heading, lines[0], lines[1], more]
      },
    }
  })
}
