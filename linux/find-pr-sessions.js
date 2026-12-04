import { classifyPRSessions } from "./classify-pr-sessions.js"
import { findPRSessions, normalizePRResumeURL } from "./pr-resume.js"

try {
  if (process.argv.length !== 6) {
    throw new Error(
      "Expected the OMP agent directory, scope ID, GitHub pull request URL, and profile."
    )
  }

  const [, , agentDir, id, url, profile] = process.argv
  const candidates = await findPRSessions({ agentDir, id }, url)
  const matches = await classifyPRSessions({
    agentDir,
    profile,
    url: normalizePRResumeURL(url),
    candidates,
  })
  process.stdout.write(`${JSON.stringify(matches)}\n`)
} catch (error) {
  console.error(error.message)
  process.exitCode = 1
}
