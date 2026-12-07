import { findPRSessionByTitle } from "./pr-resume.js"

const [, , agentDir, id, url] = process.argv
if (process.argv.length === 5) {
  try {
    const sessionId = await findPRSessionByTitle({ agentDir, id }, url)
    if (sessionId) process.stdout.write(`${sessionId}\n`)
  } catch {
    // An unavailable archive is not sufficient evidence for automatic resume.
  }
}
