import { findPRSessions } from "./pr-resume.js"

try {
  if (process.argv.length !== 5) {
    throw new Error("Expected the OMP agent directory, scope ID, and GitHub pull request URL.")
  }

  const [, , agentDir, id, url] = process.argv
  const candidates = await findPRSessions({ agentDir, id }, url)
  const shellFields = ["sessionId", "cwd", "evidence", "updatedAt"]
  process.stdout.write(`${JSON.stringify(candidates, shellFields)}\n`)
} catch (error) {
  console.error(error.message)
  process.exitCode = 1
}
