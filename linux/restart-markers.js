import { randomUUID } from "node:crypto"
import {
  closeSync,
  constants,
  fsyncSync,
  lstatSync,
  mkdirSync,
  openSync,
  renameSync,
  unlinkSync,
  writeFileSync,
} from "node:fs"
import path from "node:path"

export function writePrivateMarker(launch, filename, identity) {
  try {
    ensurePrivateDirectory(launch.directory, { create: false })
    writePrivateJson(path.join(launch.directory, filename), identity)
  } catch {
    // A marker correlates observations but is never required for a restart.
  }
}

// Synchronous counterpart to the private path rules in transport.js: yielding
// here would let a context switch or explicit exit race the final shutdown gate.
export function ensurePrivateDirectory(directory, { create }) {
  if (!path.isAbsolute(directory)) {
    throw new Error("Restart markers require an absolute directory")
  }

  const absolute = path.resolve(directory)
  let current = path.parse(absolute).root
  for (const component of absolute.split(path.sep).filter(Boolean)) {
    current = path.join(current, component)
    let info
    try {
      info = lstatSync(current)
    } catch (error) {
      if (!create || error.code !== "ENOENT") throw error

      try {
        mkdirSync(current, { mode: 0o700 })
      } catch (creationError) {
        if (creationError.code !== "EEXIST") throw creationError
      }
      info = lstatSync(current)
    }

    if (!info.isDirectory()) {
      throw new Error("Restart markers require real directories")
    }
    if (current === absolute) {
      if (info.uid !== process.getuid() || (info.mode & 0o077) !== 0) {
        throw new Error("Restart markers require a private directory")
      }
    } else {
      const trustedOwner = info.uid === 0 || info.uid === process.getuid()
      const stickyTmp = current === "/tmp" && info.uid === 0 && (info.mode & 0o1000) !== 0
      if (!trustedOwner || ((info.mode & 0o022) !== 0 && !stickyTmp)) {
        throw new Error("Restart markers require trusted directories")
      }
    }
  }
}

export function privateFileExists(file) {
  let info
  try {
    info = lstatSync(file)
  } catch (error) {
    if (error.code === "ENOENT") return false
    throw error
  }

  if (!info.isFile() || info.uid !== process.getuid() || (info.mode & 0o077) !== 0) {
    throw new Error("Restart markers require a private regular file")
  }
  return true
}

export function writePrivateJson(file, value) {
  privateFileExists(file)
  const temporary = `${file}.${process.pid}.${randomUUID()}.tmp`
  const flags = constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL | constants.O_NOFOLLOW
  const descriptor = openSync(temporary, flags, 0o600)
  try {
    try {
      writeFileSync(descriptor, `${JSON.stringify(value)}\n`, "utf8")
      fsyncSync(descriptor)
    } finally {
      closeSync(descriptor)
    }
    privateFileExists(file)
    renameSync(temporary, file)
  } catch (error) {
    unlinkSync(temporary)
    throw error
  }
}
