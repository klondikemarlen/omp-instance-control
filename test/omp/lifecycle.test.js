import assert from "node:assert/strict"
import { mkdtemp, mkdir, readdir, readFile, rename, rm, stat, writeFile } from "node:fs/promises"
import http from "node:http"
import { tmpdir } from "node:os"
import path from "node:path"
import test from "node:test"
import { setTimeout as delay } from "node:timers/promises"
import { fileURLToPath } from "node:url"

import { createTransport, writePrivateJson } from "../../linux/transport.js"
import { createMessageRequest, createRequest, getScope } from "../../protocol/index.js"
import { createEventBus, createExtensionApi, createSdk } from "./lifecycle-fixture.js"
import { createRestartDirectoryFixture, observationFile } from "./restart-directory-fixture.js"

import instanceControl from "../../omp/index.js"

test("when launcher identity is invalid, only nested print mode ignores the inherited launch", async (t) => {
  // Arrange
  const launchDirectory = await mkdtemp(path.join(tmpdir(), "ic-inherited-launch-"))
  t.after(() => rm(launchDirectory, { recursive: true, force: true }))

  const token = "1".repeat(32)
  const environment = {
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launchDirectory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: token,
  }
  for (const [key, value] of Object.entries(environment)) {
    const previous = process.env[key]
    process.env[key] = value
    t.after(() => {
      if (previous === undefined) delete process.env[key]
      else process.env[key] = previous
    })
  }

  const launchPath = path.join(launchDirectory, "launch.json")
  const handoffPath = path.join(launchDirectory, "handoff.json")
  const handoff = {
    token,
  }
  await writePrivateJson(handoffPath, handoff)
  const launch = {
    version: 1,
    token,
    pid: process.ppid,
    scope: getScope({ cwd: launchDirectory }),
    extensionPath: fileURLToPath(new URL("../../omp/index.js", import.meta.url)),
    builtinFlags: [],
  }
  const invalidIdentity = {
    code: "INVALID_LAUNCHER",
    message: "Launcher identity does not match this OMP process.",
  }
  await writePrivateJson(launchPath, {
    ...launch,
    pid: process.pid,
  })

  // Act and Assert
  await t.test(
    "when a print advisor inherits the launch, it leaves the parent untouched",
    async () => {
      // Arrange
      const handlers = new Map()
      const extension = createExtensionApi(createEventBus(), handlers)
      const ctx = {
        agent: { kind: "main" },
        mode: "print",
      }

      // Act
      await instanceControl(extension.api)
      await handlers.get("session_start")({}, ctx)
      await handlers.get("session_shutdown")?.({}, ctx)

      // Assert
      assert.deepEqual(JSON.parse(await readFile(handoffPath, "utf8")), handoff)
      assert.deepEqual((await readdir(launchDirectory)).sort(), ["handoff.json", "launch.json"])
    }
  )

  await t.test(
    "when the main terminal has the wrong parent, startup rejects its identity",
    async () => {
      // Arrange
      const handlers = new Map()
      const extension = createExtensionApi(createEventBus(), handlers)
      const ctx = {
        agent: { kind: "main" },
        mode: "tui",
      }

      await instanceControl(extension.api)

      // Act and Assert
      await assert.rejects(async () => handlers.get("session_start")({}, ctx), invalidIdentity)
      assert.deepEqual(JSON.parse(await readFile(handoffPath, "utf8")), handoff)
      assert.deepEqual((await readdir(launchDirectory)).sort(), ["handoff.json", "launch.json"])
    }
  )

  await t.test("when the protocol version or token is wrong, adapter loading fails", async () => {
    // Arrange
    const extension = createExtensionApi(createEventBus(), new Map())

    // Act and Assert
    await writePrivateJson(launchPath, {
      ...launch,
      version: 2,
    })
    await assert.rejects(instanceControl(extension.api), invalidIdentity)

    await writePrivateJson(launchPath, {
      ...launch,
      token: "2".repeat(32),
    })
    await assert.rejects(instanceControl(extension.api), invalidIdentity)
  })
})

test("when agent-end arrives during shutdown, removed endpoint records stay removed", async () => {
  // Arrange
  const root = await mkdtemp(path.join(tmpdir(), "ic-life-"))
  const launchDirectory = path.join(root, "launch")
  await mkdir(launchDirectory, { mode: 0o700 })
  const scope = getScope({ env: { HOME: root } })
  const token = "1".repeat(32)
  await writePrivateJson(path.join(launchDirectory, "launch.json"), {
    version: 1,
    token,
    pid: process.ppid,
    scope,
    extensionPath: fileURLToPath(new URL("../../omp/index.js", import.meta.url)),
    lastRestart: null,
    builtinFlags: [],
  })
  const environment = {
    HOME: root,
    PI_CONFIG_DIR: path.join(root, ".omp"),
    PI_CODING_AGENT_DIR: path.join(root, ".omp", "agent"),
    OMP_PROFILE: "",
    PI_PROFILE: "",
    XDG_RUNTIME_DIR: root,
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launchDirectory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: token,
  }
  const previous = Object.fromEntries(
    Object.keys(environment).map((key) => [key, process.env[key]])
  )
  Object.assign(process.env, environment)
  const handlers = new Map()
  const ctx = {
    agent: { kind: "main" },
    mode: "tui",
    cwd: root,
    sessionManager: { getSessionId: () => "persisted-session", getSessionFile: () => null },
    ui: {
      setStatus() {},
      notify(message) {
        assert.fail(message)
      },
    },
  }
  try {
    await instanceControl({
      events: createEventBus(),
      pi: createSdk(),
      on(event, handler) {
        handlers.set(event, handler)
      },
      registerCommand() {},
      registerMessageRenderer() {},
    })
    await handlers.get("session_start")({}, ctx)
    const transport = await createTransport(scope)

    // Act
    const closing = handlers.get("session_shutdown")({}, ctx)
    await handlers.get("agent_end")({}, ctx)
    await closing

    // Assert
    assert.deepEqual(await transport.readRecords(), [])
  } finally {
    await handlers.get("session_shutdown")?.({}, ctx)
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
    await rm(root, { recursive: true, force: true })
  }
})

test("when status is queried, it exposes loaded Send Context health metadata or explicit unknown", async () => {
  // Arrange
  const root = await mkdtemp(path.join(tmpdir(), "ic-send-context-"))
  const launchDirectory = path.join(root, "launch")
  await mkdir(launchDirectory, { mode: 0o700 })
  const scope = getScope({ env: { HOME: root } })
  const token = "3".repeat(32)
  await writePrivateJson(path.join(launchDirectory, "launch.json"), {
    version: 1,
    token,
    pid: process.ppid,
    scope,
    extensionPath: fileURLToPath(new URL("../../omp/index.js", import.meta.url)),
    lastRestart: null,
    builtinFlags: [],
  })
  const environment = {
    HOME: root,
    PI_CONFIG_DIR: path.join(root, ".omp"),
    PI_CODING_AGENT_DIR: path.join(root, ".omp", "agent"),
    OMP_PROFILE: "",
    PI_PROFILE: "",
    XDG_RUNTIME_DIR: root,
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launchDirectory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: token,
  }
  const previous = Object.fromEntries(
    Object.keys(environment).map((key) => [key, process.env[key]])
  )
  Object.assign(process.env, environment)
  const handlers = new Map()
  const healthRequests = []
  const bridgeId = "c".repeat(32)
  const server = http.createServer((request, response) => {
    healthRequests.push({
      method: request.method,
      url: request.url,
      authorization: request.headers.authorization,
    })
    response.writeHead(200, { "Content-Type": "application/json" })
    response.end(
      JSON.stringify({
        ok: true,
        instanceId: bridgeId,
        endpoint: `http://127.0.0.1:${server.address().port}`,
        pid: process.pid,
        version: "2.8.0",
        protocolVersion: 1,
      })
    )
  })
  const ctx = {
    agent: { kind: "main" },
    mode: "tui",
    cwd: root,
    sessionManager: { getSessionId: () => "status-session", getSessionFile: () => null },
    ui: {
      setStatus() {},
      notify(message) {
        assert.fail(message)
      },
    },
  }

  try {
    await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve))
    await instanceControl({
      events: createEventBus(),
      pi: createSdk(),
      on(event, handler) {
        handlers.set(event, handler)
      },
      registerCommand() {},
      registerMessageRenderer() {},
    })
    await handlers.get("session_start")({}, ctx)
    const transport = await createTransport(scope)
    const [record] = await transport.readRecords()
    const endpoint = `http://127.0.0.1:${server.address().port}`
    const statePath = path.join(
      root,
      ".omp",
      "agent",
      "editor-context-bridge.json.d",
      `${bridgeId}.json`
    )
    await writePrivateJson(statePath, {
      endpoint,
      instanceId: bridgeId,
      pid: record.pid,
      version: "installed-package-version",
      protocolVersion: 1,
      token: "never-return-this",
    })

    // Act
    const response = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(response.ok, true)
    assert.equal(response.data.instanceId, record.instanceId)
    assert.deepEqual(response.data.sendContext, { version: "2.8.0", protocolVersion: 1 })
    assert.deepEqual(healthRequests, [{ method: "GET", url: "/health", authorization: undefined }])
    assert.equal(JSON.stringify(response).includes("never-return-this"), false)

    // Act
    await rm(statePath)
    const withoutPrivateState = await transport.request(
      record,
      createRequest(record.instanceId, "status")
    )

    // Assert
    assert.equal(withoutPrivateState.ok, true)
    assert.equal(withoutPrivateState.data.sendContext, null)
    assert.equal(JSON.stringify(withoutPrivateState).includes("never-return-this"), false)
    assert.equal(healthRequests.length, 1)
  } finally {
    await handlers.get("session_shutdown")?.({}, ctx)
    await new Promise((resolve) => server.close(resolve))
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
    await rm(root, { recursive: true, force: true })
  }
})

test("when the first transcript is missing, restart waits for persistence and refuses a changed context", async () => {
  // Arrange
  const root = await mkdtemp(path.join(tmpdir(), "ic-first-"))
  const launchDirectory = path.join(root, "launch")
  await mkdir(launchDirectory, { mode: 0o700 })
  const scope = getScope({ env: { HOME: root } })
  const token = "2".repeat(32)
  const sessionFile = path.join(root, "first-session.jsonl")
  await writePrivateJson(path.join(launchDirectory, "launch.json"), {
    version: 1,
    token,
    pid: process.ppid,
    scope,
    extensionPath: fileURLToPath(new URL("../../omp/index.js", import.meta.url)),
    lastRestart: null,
    builtinFlags: [],
  })
  const environment = {
    HOME: root,
    PI_CONFIG_DIR: path.join(root, ".omp"),
    PI_CODING_AGENT_DIR: path.join(root, ".omp", "agent"),
    OMP_PROFILE: "",
    PI_PROFILE: "",
    XDG_RUNTIME_DIR: root,
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launchDirectory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: token,
  }
  const previous = Object.fromEntries(
    Object.keys(environment).map((key) => [key, process.env[key]])
  )
  Object.assign(process.env, environment)
  const handlers = new Map()
  const events = createEventBus()
  let shutdowns = 0
  const ctx = {
    agent: { kind: "main" },
    mode: "tui",
    cwd: root,
    sessionManager: {
      getSessionId: () => "first-session",
      getSessionFile: () => sessionFile,
    },
    ui: {
      setStatus() {},
      notify(message) {
        assert.fail(message)
      },
    },
    shutdown() {
      shutdowns += 1
    },
  }
  const extension = createExtensionApi(events, handlers, ctx)
  try {
    await instanceControl(extension.api)
    await handlers.get("session_start")({}, ctx)
    const transport = await createTransport(scope)
    const [record] = await transport.readRecords()
    const request = createRequest(record.instanceId, "restart")

    // Act
    const accepted = await transport.request(record, request)
    const duplicate = await transport.request(record, createRequest(record.instanceId, "restart"))
    const pending = await transport.request(record, createRequest(record.instanceId, "status"))
    const shutdownsBeforePersistence = shutdowns
    await writeFile(sessionFile, '{"type":"session","id":"first-session"}\n', { mode: 0o600 })
    await handlers.get("agent_end")({}, ctx)
    const shutdownsAfterPersistence = shutdowns
    ctx.cwd = path.join(root, "different-working-directory")
    await handlers.get("session_switch")({}, ctx)
    const shutdownsAfterContextChange = shutdowns
    await handlers.get("session_shutdown")({}, ctx)

    // Assert
    assert.equal(accepted.ok, true)
    assert.equal(accepted.data.operationId, request.requestId)
    assert.equal(duplicate.data.operationId, request.requestId)
    assert.equal(pending.data.state, "restart-requested")
    assert.equal(pending.data.canRestart, false)
    assert.equal(shutdownsBeforePersistence, 0)
    assert.equal(shutdownsAfterPersistence, 1)
    assert.equal(shutdownsAfterContextChange, 1)
    await assert.rejects(readFile(path.join(launchDirectory, "handoff.json")), { code: "ENOENT" })

    const snapshot = await readRestartObservationSnapshot(scope, request.instanceId)
    const canonicalObservedAt = new Date(snapshot.observedAt).toISOString()
    assert.deepEqual(snapshot, {
      operationId: request.requestId,
      previousInstanceId: request.instanceId,
      stage: "restart-suppressed",
      observedAt: canonicalObservedAt,
    })
    await assert.rejects(readLauncherRestartObservationFile(launchDirectory), { code: "ENOENT" })
  } finally {
    await handlers.get("session_shutdown")?.({}, ctx)
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
    await rm(root, { recursive: true, force: true })
  }
})

test("when wrapper restart is pending, a child-only request cannot downgrade its handoff", async () => {
  // Arrange
  const root = await mkdtemp(path.join(tmpdir(), "ic-wrapper-restart-"))
  const launchDirectory = path.join(root, "launch")
  await mkdir(launchDirectory, { mode: 0o700 })
  const scope = getScope({ env: { HOME: root } })
  const token = "8".repeat(32)
  const sessionFile = path.join(root, "wrapper-session.jsonl")
  await writeFile(sessionFile, '{"type":"session","id":"wrapper-session"}\n', { mode: 0o600 })
  const executable = path.join(root, "ompi")
  await writeFile(executable, "#!/bin/sh\nprintf 'ompi 0.18.0\\n'\n", { mode: 0o700 })
  const nativeImage = await stat(executable, { bigint: true })
  await writePrivateJson(path.join(launchDirectory, "launch.json"), {
    version: 1,
    token,
    pid: process.ppid,
    scope,
    extensionPath: fileURLToPath(new URL("../../omp/index.js", import.meta.url)),
    canRestartWrapper: true,
    lastRestart: null,
    builtinFlags: [],
    native: {
      executable,
      version: "0.18.0",
      device: nativeImage.dev.toString(),
      inode: nativeImage.ino.toString(),
    },
  })
  const environment = {
    HOME: root,
    PI_CONFIG_DIR: path.join(root, ".omp"),
    PI_CODING_AGENT_DIR: path.join(root, ".omp", "agent"),
    OMP_PROFILE: "",
    PI_PROFILE: "",
    XDG_RUNTIME_DIR: root,
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launchDirectory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: token,
  }
  const previous = Object.fromEntries(
    Object.keys(environment).map((key) => [key, process.env[key]])
  )
  Object.assign(process.env, environment)
  const handlers = new Map()
  const events = createEventBus()
  const shutdownRequested = Promise.withResolvers()
  const ctx = {
    agent: { kind: "main" },
    mode: "tui",
    cwd: root,
    sessionManager: {
      getSessionId: () => "wrapper-session",
      getSessionFile: () => sessionFile,
    },
    ui: {
      setStatus() {},
      notify(message) {
        assert.fail(message)
      },
    },
    shutdown() {
      shutdownRequested.resolve()
    },
  }
  const extension = createExtensionApi(events, handlers, ctx)

  try {
    await instanceControl(extension.api)
    await handlers.get("session_start")({}, ctx)
    const transport = await createTransport(scope)
    const [record] = await transport.readRecords()
    const request = createRequest(record.instanceId, "restart-wrapper")

    // Act
    const accepted = await transport.request(record, request)
    await shutdownRequested.promise
    const conflicting = await transport.request(record, createRequest(record.instanceId, "restart"))
    await handlers.get("session_shutdown")({}, ctx)
    const handoff = JSON.parse(await readFile(path.join(launchDirectory, "handoff.json"), "utf8"))

    // Assert
    assert.equal(accepted.ok, true)
    assert.equal(accepted.requestId, request.requestId)
    assert.equal(accepted.data.operationId, request.requestId)
    assert.equal(conflicting.ok, false)
    assert.equal(conflicting.error.code, "RESTART_ALREADY_PENDING")
    assert.equal(handoff.operationId, request.requestId)
    assert.equal(handoff.instanceId, record.instanceId)
    assert.equal(handoff.restartWrapper, true)
  } finally {
    await handlers.get("session_shutdown")?.({}, ctx)
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
    await rm(root, { recursive: true, force: true })
  }
})

test("when a matching explicit exit follows shutdown, restart remains suppressed even after late rejection", async () => {
  // Arrange
  const root = await mkdtemp(path.join(tmpdir(), "ic-exit-precedence-"))
  const launchDirectory = path.join(root, "launch")
  await mkdir(launchDirectory, { mode: 0o700 })
  const scope = getScope({ env: { HOME: root } })
  const token = "3".repeat(32)
  const sessionFile = path.join(root, "session.jsonl")
  await writeFile(sessionFile, '{"type":"session","id":"exit-session"}\n', { mode: 0o600 })
  await writePrivateJson(path.join(launchDirectory, "launch.json"), {
    version: 1,
    token,
    pid: process.ppid,
    scope,
    extensionPath: fileURLToPath(new URL("../../omp/index.js", import.meta.url)),
    canRestartWrapper: true,
    lastRestart: null,
    builtinFlags: [],
  })
  const environment = {
    HOME: root,
    PI_CONFIG_DIR: path.join(root, ".omp"),
    PI_CODING_AGENT_DIR: path.join(root, ".omp", "agent"),
    OMP_PROFILE: "",
    PI_PROFILE: "",
    XDG_RUNTIME_DIR: root,
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launchDirectory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: token,
  }
  const previous = Object.fromEntries(
    Object.keys(environment).map((key) => [key, process.env[key]])
  )
  Object.assign(process.env, environment)
  const events = createEventBus()
  const handlers = new Map()
  const shutdownStarted = Promise.withResolvers()
  const shutdownResult = Promise.withResolvers()
  const lateRejection = Promise.withResolvers()
  const ctx = {
    agent: { kind: "main" },
    mode: "tui",
    cwd: root,
    sessionManager: {
      getSessionId: () => "exit-session",
      getSessionFile: () => sessionFile,
    },
    ui: {
      setStatus() {},
      notify: lateRejection.resolve,
    },
    shutdown() {
      shutdownStarted.resolve()
      return shutdownResult.promise
    },
  }
  const extension = createExtensionApi(events, handlers, ctx)

  try {
    await instanceControl(extension.api)
    await handlers.get("session_start")({}, ctx)
    const transport = await createTransport(scope)
    const [record] = await transport.readRecords()
    const request = createRequest(record.instanceId, "restart")

    // Act
    const accepted = await transport.request(record, request)
    await shutdownStarted.promise
    events.emit("omp-exit-command:exit-requested", { sessionId: "exit-session" })
    const status = await transport.request(record, createRequest(record.instanceId, "status"))
    const rejected = await transport.request(record, createRequest(record.instanceId, "restart"))
    const rejectedWrapper = await transport.request(
      record,
      createRequest(record.instanceId, "restart-wrapper")
    )
    await handlers.get("session_shutdown")({}, ctx)
    shutdownResult.reject(new Error("late host shutdown rejection"))
    const notification = await lateRejection.promise

    // Assert
    assert.equal(accepted.ok, true)
    assert.equal(accepted.data.operationId, request.requestId)
    assert.equal(status.data.canRestart, false)
    assert.equal(rejected.ok, false)
    assert.equal(rejected.error.code, "EXPLICIT_EXIT_REQUESTED")
    assert.equal(rejectedWrapper.ok, false)
    assert.equal(rejectedWrapper.error.code, "EXPLICIT_EXIT_REQUESTED")
    assert.match(notification, /could not accept graceful shutdown/)

    const snapshot = await readRestartObservationSnapshot(scope, request.instanceId)
    const canonicalObservedAt = new Date(snapshot.observedAt).toISOString()
    assert.deepEqual(snapshot, {
      operationId: request.requestId,
      previousInstanceId: request.instanceId,
      stage: "restart-suppressed",
      observedAt: canonicalObservedAt,
    })
    await assert.rejects(readLauncherRestartObservationFile(launchDirectory), { code: "ENOENT" })
    await assert.rejects(readFile(path.join(launchDirectory, "handoff.json")), { code: "ENOENT" })
  } finally {
    await handlers.get("session_shutdown")?.({}, ctx)
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
    await rm(root, { recursive: true, force: true })
  }
})

test("when an installed update appears during manual restart, it only notifies and keeps the accepted image pinned", async () => {
  // Arrange
  const root = await mkdtemp(path.join(tmpdir(), "ic-native-notify-"))
  const launchDirectory = path.join(root, "launch")
  await mkdir(launchDirectory, { mode: 0o700 })
  const scope = getScope({ env: { HOME: root } })
  const token = "4".repeat(32)
  const executable = path.join(root, "ompi")
  await writeFile(executable, "#!/bin/sh\nprintf 'ompi 0.16.0\\n'\n", { mode: 0o700 })
  const acceptedImage = await stat(executable, { bigint: true })
  const sessionFile = path.join(root, "session.jsonl")
  await writeFile(sessionFile, '{"type":"session","id":"automatic-session"}\n', { mode: 0o600 })
  await writePrivateJson(path.join(launchDirectory, "launch.json"), {
    version: 1,
    token,
    pid: process.ppid,
    scope,
    extensionPath: fileURLToPath(new URL("../../omp/index.js", import.meta.url)),
    canRestartWrapper: true,
    lastRestart: null,
    builtinFlags: [],
    native: {
      executable,
      version: "0.16.0",
      device: acceptedImage.dev.toString(),
      inode: acceptedImage.ino.toString(),
    },
  })
  const environment = {
    HOME: root,
    PI_CONFIG_DIR: path.join(root, ".omp"),
    PI_CODING_AGENT_DIR: path.join(root, ".omp", "agent"),
    OMP_PROFILE: "",
    PI_PROFILE: "",
    XDG_RUNTIME_DIR: root,
    OMP_INSTANCE_CONTROL_LAUNCH_DIR: launchDirectory,
    OMP_INSTANCE_CONTROL_LAUNCH_TOKEN: token,
  }
  const previous = Object.fromEntries(
    Object.keys(environment).map((key) => [key, process.env[key]])
  )
  Object.assign(process.env, environment)
  const events = createEventBus()
  const handlers = new Map()
  const notifications = []
  const shutdownRequested = Promise.withResolvers()
  let shutdowns = 0
  const ctx = {
    agent: { kind: "main" },
    mode: "tui",
    cwd: root,
    sessionManager: {
      getSessionId: () => "automatic-session",
      getSessionFile: () => sessionFile,
    },
    ui: {
      setStatus() {},
      notify(message, level) {
        notifications.push({ message, level })
      },
    },
    shutdown() {
      shutdowns += 1
      shutdownRequested.resolve()
    },
  }
  const extension = createExtensionApi(events, handlers, ctx)
  try {
    await instanceControl(extension.api)
    await handlers.get("session_start")({}, ctx)
    const transport = await createTransport(scope)
    const [record] = await transport.readRecords()
    const replacement = `${executable}.new`
    await writeFile(replacement, "#!/bin/sh\nprintf 'ompi 0.17.0\\n'\n", { mode: 0o700 })

    // Act
    const manual = await transport.request(
      record,
      createRequest(record.instanceId, "restart-wrapper")
    )
    await shutdownRequested.promise
    await rename(replacement, executable)
    const deadline = performance.now() + 10_000
    let status
    do {
      status = await transport.request(record, createRequest(record.instanceId, "status"))
      if (status.data.native.state === "available") break
      await delay(25)
    } while (performance.now() < deadline)
    const laterImage = await stat(executable, { bigint: true })
    const duplicate = await transport.request(record, {
      ...createRequest(record.instanceId, "restart-wrapper"),
      nativeTarget: {
        device: laterImage.dev.toString(),
        inode: laterImage.ino.toString(),
        size: laterImage.size.toString(),
        modifiedNs: laterImage.mtimeNs.toString(),
      },
    })
    await handlers.get("session_shutdown")({}, ctx)
    const handoff = JSON.parse(await readFile(path.join(launchDirectory, "handoff.json"), "utf8"))

    // Assert
    assert.equal(status.data.state, "restart-requested")
    assert.deepEqual(status.data.native, {
      runningVersion: "0.16.0",
      installedVersion: "0.17.0",
      state: "available",
    })
    assert.equal(
      notifications.some(
        ({ message, level }) =>
          message === "Installed native ompi 0.17.0 detected; run /ompi restart to apply." &&
          level === "info"
      ),
      true
    )
    assert.equal(shutdowns, 1)
    assert.equal(duplicate.data.operationId, status.data.operationId)
    assert.equal(manual.data.operationId, status.data.operationId)
    assert.equal(handoff.operationId, status.data.operationId)
    assert.equal(handoff.restartWrapper, true)
    assert.deepEqual(handoff.nativeTarget, {
      device: acceptedImage.dev.toString(),
      inode: acceptedImage.ino.toString(),
      size: acceptedImage.size.toString(),
      modifiedNs: acceptedImage.mtimeNs.toString(),
    })
  } finally {
    await handlers.get("session_shutdown")?.({}, ctx)
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
    await rm(root, { recursive: true, force: true })
  }
})

async function readRestartObservationSnapshot(scope, previousInstanceId) {
  const file = observationFile(scope, previousInstanceId)
  return JSON.parse(await readFile(file, "utf8"))
}

function readLauncherRestartObservationFile(launchDirectory) {
  return readFile(path.join(launchDirectory, "restart-observation.json"))
}

test("when status is queried, the loaded OMP version is included only when available", async () => {
  for (const ompVersion of ["19.2.0", undefined]) {
    // Arrange
    const fixture = await createRestartDirectoryFixture({
      ompVersion,
    })
    const { transport, record } = fixture

    try {
      // Act
      const response = await transport.request(record, createRequest(record.instanceId, "status"))

      // Assert
      assert.equal(response.ok, true)
      assert.equal(Object.hasOwn(response.data, "ompVersion"), ompVersion !== undefined)
      assert.equal(response.data.ompVersion, ompVersion)
    } finally {
      await fixture.close()
    }
  }
})

test("when status is queried again, the adapter reads the current OMP session title", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture()
  const { api, transport, record } = fixture
  function readStatus() {
    const request = createRequest(record.instanceId, "status")
    return transport.request(record, request)
  }

  try {
    // Act / Assert
    assert.equal((await readStatus()).data.sessionTitle, null)

    let sessionTitle = "First title"
    api.getSessionName = () => sessionTitle
    assert.equal((await readStatus()).data.sessionTitle, "First title")

    sessionTitle = "Renamed title"
    assert.equal((await readStatus()).data.sessionTitle, "Renamed title")
    const [registration] = await transport.readRecords()
    assert.equal(Object.hasOwn(registration, "sessionTitle"), false)

    sessionTitle = "\t\u0085 "
    assert.equal((await readStatus()).data.sessionTitle, null)

    sessionTitle = undefined
    assert.equal((await readStatus()).data.sessionTitle, null)

    api.getSessionName = () => {
      throw new Error("Session name unavailable")
    }
    assert.equal((await readStatus()).data.sessionTitle, null)
  } finally {
    await fixture.close()
  }
})

test("when the working directory disappears before wrapper restart, admission rejects without closing OMP", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture({
    withInstalledWrapper: true,
  })
  const { cwd, moved, transport, record } = fixture
  const request = {
    ...createRequest(record.instanceId, "restart-wrapper"),
    nativeTarget: fixture.nativeTarget,
  }
  try {
    await rename(cwd, moved)

    // Act
    const response = await transport.request(record, request)
    const unavailable = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(response.ok, false)
    assert.equal(response.error.code, "CWD_UNAVAILABLE")
    assert.equal(fixture.shutdowns, 0)
    assert.equal(unavailable.data.canRestart, false)
    assert.equal(unavailable.data.state, "running")
    assert.equal(unavailable.data.operationId, null)

    // Act
    await rename(moved, cwd)
    const retry = await transport.request(record, request)
    await fixture.shutdownRequested.promise

    // Assert
    assert.equal(retry.data.state, "accepted")
    assert.equal(fixture.shutdowns, 1)
  } finally {
    await fixture.close()
  }
})

test("when the working directory disappears while awaiting persistence, restart stays pending without closing OMP", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture()
  const { cwd, moved, sessionFile, transport, record, handlers, ctx } = fixture
  try {
    await rm(sessionFile)
    const accepted = await transport.request(record, createRequest(record.instanceId, "restart"))
    await rename(cwd, moved)
    await writeFile(sessionFile, '{"type":"session","id":"cwd-session"}\n', { mode: 0o600 })

    // Act
    await handlers.get("agent_end")({}, ctx)
    const unavailable = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(fixture.shutdowns, 0)
    assert.equal(unavailable.data.canRestart, false)
    assert.equal(unavailable.data.operationId, accepted.data.operationId)
    assert.equal(
      fixture.notifications.some(({ message }) => message.includes("working directory")),
      true
    )

    // Act
    await rename(moved, cwd)
    await handlers.get("agent_end")({}, ctx)
    await fixture.shutdownRequested.promise
    const recovered = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(fixture.shutdowns, 1)
    assert.equal(recovered.data.state, "restart-requested")
    assert.equal(recovered.data.operationId, accepted.data.operationId)
  } finally {
    await fixture.close()
  }
})

test("when restart prerequisites are unavailable, peer send still submits without shutdown", async () => {
  // Arrange
  const calls = []
  const fixture = await createRestartDirectoryFixture({ sendMessages: calls })
  const request = {
    ...createMessageRequest(
      fixture.record.instanceId,
      "literal\npeer content",
      "steer",
      "peer-request"
    ),
  }
  try {
    await rm(fixture.sessionFile)
    await rename(fixture.cwd, fixture.moved)

    // Act
    const response = await fixture.transport.request(fixture.record, request)

    // Assert
    assert.equal(response.ok, true)
    assert.equal(response.data.state, "submitted")
    assert.equal(response.data.messageId, "peer-request")
    assert.equal(response.data.delivery, "steer")
    assert.equal(calls.length, 1)
    assert.equal(calls[0].content.customType, "ompi-peer-message")
    assert.equal(calls[0].content.display, true)
    assert.ok(calls[0].content.content.endsWith("literal\npeer content"))
    assert.deepEqual(calls[0].content.details, {
      requestId: "peer-request",
      delivery: "steer",
    })
    assert.deepEqual(calls[0].options, { triggerTurn: true, deliverAs: "steer" })
    assert.equal(fixture.shutdowns, 0)
  } finally {
    await fixture.close()
  }
})

test("when a branch retains its session ID, stale sends and restarts are rejected", async () => {
  // Arrange
  const submissions = []
  const fixture = await createRestartDirectoryFixture({ sendMessages: submissions })
  try {
    const { record, ctx, handlers, transport } = fixture
    const staleGuard = { expectedSessionId: record.sessionId, conversation: record.conversation }
    const message = createMessageRequest(record.instanceId, "Peer context", "followUp")

    // Act
    await handlers.get("session_branch")({}, ctx)
    const response = await transport.request(record, createRequest(record.instanceId, "status"))
    const next = response.data

    // Assert
    assert.equal(next.sessionId, record.sessionId)
    assert.notEqual(next.conversation, record.conversation)
    for (const request of [message, createRequest(record.instanceId, "restart")]) {
      const result = await transport.request(record, { ...request, ...staleGuard })
      assert.equal(result.ok, false)
      assert.equal(result.error.code, "CONVERSATION_CHANGED")
    }
    const wrongSession = await transport.request(record, {
      ...message,
      expectedSessionId: "another-session",
      conversation: next.conversation,
    })
    assert.equal(wrongSession.ok, false)
    assert.equal(wrongSession.error.code, "CONVERSATION_CHANGED")
    assert.deepEqual(submissions, [])
    assert.equal(fixture.shutdowns, 0)

    const current = await transport.request(record, {
      ...message,
      expectedSessionId: next.sessionId,
      conversation: next.conversation,
    })
    assert.equal(current.data.state, "submitted")
    assert.equal(submissions.length, 1)
  } finally {
    await fixture.close()
  }
})

test("when a guarded restart is pending, a second request cannot claim it", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture()
  try {
    const { record, transport } = fixture
    await rm(fixture.sessionFile)
    const guard = { expectedSessionId: record.sessionId, conversation: record.conversation }
    const initial = await transport.request(record, {
      ...createRequest(record.instanceId, "restart", "first"),
      ...guard,
    })

    // Act
    const competing = await transport.request(record, {
      ...createRequest(record.instanceId, "restart", "second"),
      ...guard,
    })

    // Assert
    assert.equal(initial.data.operationId, "first")
    assert.equal(competing.ok, false)
    assert.equal(competing.error.code, "RESTART_ALREADY_PENDING")
    assert.equal(fixture.shutdowns, 0)
  } finally {
    await fixture.close()
  }
})

test("when the session switches, an acknowledged guarded restart no longer applies", async () => {
  // Arrange
  const fixture = await createRestartDirectoryFixture()
  try {
    const { record, ctx, handlers, transport } = fixture
    await rm(fixture.sessionFile)
    const initial = await transport.request(record, {
      ...createRequest(record.instanceId, "restart", "before-switch"),
      expectedSessionId: record.sessionId,
      conversation: record.conversation,
    })
    assert.equal(initial.data.state, "accepted")

    // Act
    // The conversation can switch back to the same persisted identity before it settles.
    await handlers.get("session_switch")({}, ctx)
    await writeFile(fixture.sessionFile, '{"type":"session","id":"cwd-session"}\n', { mode: 0o600 })
    await handlers.get("agent_end")({}, ctx)

    const status = await transport.request(record, createRequest(record.instanceId, "status"))

    // Assert
    assert.equal(status.data.state, "running")
    assert.equal(status.data.refusedRestartOperationId, initial.data.operationId)
    assert.equal(fixture.shutdowns, 0)
  } finally {
    await fixture.close()
  }
})

test("when the host message API is unavailable, peer send refuses without shutdown", async () => {
  // Arrange
  const calls = []
  const fixture = await createRestartDirectoryFixture({ sendMessages: calls })
  try {
    delete fixture.api.sendMessage
    const status = await fixture.transport.request(
      fixture.record,
      createRequest(fixture.record.instanceId, "status")
    )
    assert.equal(status.data.canSend, false)

    // Act
    const response = await fixture.transport.request(
      fixture.record,
      createMessageRequest(fixture.record.instanceId, "hello", "followUp")
    )

    // Assert
    assert.equal(response.ok, false)
    assert.equal(response.error.code, "SEND_API_UNAVAILABLE")
    assert.deepEqual(calls, [])
    assert.equal(fixture.shutdowns, 0)
  } finally {
    await fixture.close()
  }
})

test("when exit is requested, peer messages cannot wake the closing conversation", async () => {
  // Arrange
  const calls = []
  const fixture = await createRestartDirectoryFixture({ sendMessages: calls })
  try {
    fixture.api.events.emit("omp-exit-command:exit-requested", { sessionId: "cwd-session" })
    const status = await fixture.transport.request(
      fixture.record,
      createRequest(fixture.record.instanceId, "status")
    )
    assert.equal(status.data.canSend, false)

    // Act
    const response = await fixture.transport.request(
      fixture.record,
      createMessageRequest(fixture.record.instanceId, "hello", "steer")
    )

    // Assert
    assert.equal(response.ok, false)
    assert.equal(response.error.code, "INSTANCE_CLOSING")
    assert.deepEqual(calls, [])
    assert.equal(fixture.shutdowns, 0)
  } finally {
    await fixture.close()
  }
})
