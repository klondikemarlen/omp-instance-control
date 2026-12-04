import { createPRResumeRequests } from "../cli/pr-resume.js"
import { normalizePRResumeURL } from "../linux/pr-resume.js"
import { resumePullRequest } from "./pr-resume.js"

export function registerPRResumeControl(pi, getRuntime) {
  const requests = createPRResumeRequests(normalizePRResumeURL)
  registerAgentTool(pi, getRuntime, requests)

  return async function runPRResume(url, ctx) {
    const state = getRuntime()
    return requests.run(url, terminalIdentity(state, ctx), () =>
      resumePullRequest(url, ctx, getRuntime, pi)
    )
  }
}

function registerAgentTool(pi, getRuntime, requests) {
  const z = pi.zod
  if (typeof pi.registerTool !== "function" || !z) return

  pi.registerTool({
    name: "ompi_pr_resume",
    label: "Resume PR conversation",
    description:
      "Request a PR conversation resume in this managed terminal, or check its result by request ID. A request only prepares /ompi resume in an empty editor; the user must submit it, choose, and confirm. Never use it to switch another terminal.",
    approval: "write",
    parameters: z.object({
      action: z.enum(["request", "status"]),
      url: z.string().optional(),
      requestId: z.string().optional(),
    }),
    async execute(_toolCallId, { action, url, requestId }, _signal, _onUpdate, ctx) {
      const state = getRuntime()
      const { SessionManager } = pi.pi
      let result
      if (
        !state ||
        state.launch.pid !== process.ppid ||
        ctx.agent.kind !== "main" ||
        ctx.mode !== "tui" ||
        state.ctx.sessionManager !== ctx.sessionManager ||
        state.ctx.cwd !== ctx.cwd ||
        typeof SessionManager !== "function" ||
        !(ctx.sessionManager instanceof SessionManager) ||
        ctx.sessionManager.getHeader().origin !== undefined
      ) {
        result = refused("PR resume requires a local launcher-managed OMP terminal.")
      } else {
        const terminal = {
          ...terminalIdentity(state, ctx),
          getDraft: () => ctx.ui.getEditorText?.(),
          setDraft: (text) => ctx.ui.setEditorText(text),
        }
        if (action === "status") {
          result = requests.status(requestId, terminal)
        } else if (
          state.closing ||
          state.pending ||
          state.shutdownRequested ||
          state.exitRequestedSessionId ||
          state.resumingPR ||
          !hasDraftAccess(ctx)
        ) {
          result = refused("This terminal cannot prepare a PR resume right now.")
        } else {
          result = requests.request(url, terminal)
        }
      }

      return {
        content: [
          {
            type: "text",
            text: JSON.stringify(result),
          },
        ],
        details: result,
      }
    },
  })
}

function terminalIdentity(state, ctx) {
  return {
    id: state?.instanceId,
    sessionId: ctx.sessionManager?.getSessionId(),
    sessionFile: ctx.sessionManager?.getSessionFile(),
    cwd: ctx.cwd,
  }
}

function hasDraftAccess(ctx) {
  return typeof ctx.ui.getEditorText === "function" && typeof ctx.ui.setEditorText === "function"
}

function refused(message) {
  return { status: "refused", message }
}
