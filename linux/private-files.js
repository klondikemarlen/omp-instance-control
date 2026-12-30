import { constants } from "node:fs"
import { lstat, open } from "node:fs/promises"
import os from "node:os"
import path from "node:path"

export function currentUid() {
  return typeof process.getuid === "function" ? process.getuid() : os.userInfo().uid
}

export async function assertExistingPrivateDirectory(directory) {
  const absolute = path.resolve(directory)
  const components = absolute.split(path.sep).filter(Boolean)
  let current = path.parse(absolute).root
  for (const component of components) {
    current = path.join(current, component)
    const info = await lstat(current)
    if (info.isSymbolicLink() || !info.isDirectory()) {
      throw new Error(`Unsafe private directory: ${current}`)
    }
    if (current === absolute) {
      if (info.uid !== currentUid() || (info.mode & 0o077) !== 0) {
        throw new Error(`Unsafe private directory: ${current}`)
      }
      continue
    }
    const trustedOwner = info.uid === 0 || info.uid === currentUid()
    const stickyTmp = current === "/tmp" && info.uid === 0 && (info.mode & 0o1000) !== 0
    if (!trustedOwner || ((info.mode & 0o022) !== 0 && !stickyTmp)) {
      throw new Error(`Unsafe private directory ancestor: ${current}`)
    }
  }
}

export async function assertPrivateFile(file) {
  let info
  try {
    info = await lstat(file)
  } catch (error) {
    if (error.code === "ENOENT") return null
    throw error
  }
  if (info.isSymbolicLink() || !info.isFile()) {
    throw new Error(`Unsafe private file: ${file} is not a regular file`)
  }
  if (info.uid !== currentUid()) {
    throw new Error(`Unsafe private file: ${file} is not owned by the current user`)
  }
  if ((info.mode & 0o077) !== 0) {
    throw new Error(`Unsafe private file: ${file} is accessible by other users`)
  }
  return info
}

export async function readPrivateJson(file) {
  await assertPrivateFile(file)
  const handle = await open(file, constants.O_RDONLY | (constants.O_NOFOLLOW ?? 0))
  try {
    const info = await handle.stat()
    if (!info.isFile() || info.uid !== currentUid() || (info.mode & 0o077) !== 0) {
      throw new Error(`Unsafe private file: ${file}`)
    }
    return JSON.parse(await handle.readFile("utf8"))
  } finally {
    await handle.close()
  }
}
