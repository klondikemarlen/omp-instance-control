import { findPRSessionByTitle } from "./pr-resume.js"

const [, , agentDir, id, url] = process.argv
if (process.argv.length === 5) {
  try {
    const result = await findPRSessionByTitle({ agentDir, id }, url)
    if (result) process.stdout.write(`${JSON.stringify(result)}\n`)
  } catch {
    // An unavailable archive is not sufficient evidence for automatic resume.
  }
}
