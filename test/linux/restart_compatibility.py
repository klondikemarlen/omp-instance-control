#!/usr/bin/env python3
"""Exercise managed restart and model restoration in disposable Linux PTYs."""

import argparse
import ctypes
from datetime import datetime, timezone
import errno
import fcntl
import json
import os
from pathlib import Path
import pty
import select
import shutil
import signal
import struct
import subprocess
import sys
import tempfile
import termios
import time
import uuid
from dataclasses import dataclass


START_TIMEOUT = 20
RESTART_TIMEOUT = 35
PROFILE = "restart-control"
PROVIDER = "restart-smoke"
MODEL = f"{PROVIDER}/saved"
FALLBACK = f"{PROVIDER}/fallback"

# session_start observes the resolved model, not the requested model or transcript header.
OBSERVER = """
import { appendFileSync } from "node:fs";
export default function (pi) {
  pi.on("session_start", (_event, ctx) => {
    appendFileSync(process.env.RESTART_SMOKE_OBSERVATIONS, JSON.stringify({
      pid: process.pid,
      cwd: ctx.cwd,
      profile: process.env.OMP_PROFILE || "default",
      sessionId: ctx.sessionManager.getSessionId(),
      sessionFile: ctx.sessionManager.getSessionFile(),
      model: ctx.model ? `${ctx.model.provider}/${ctx.model.id}` : null,
    }) + "\\n");
  });
}
"""


class Failure(Exception):
    pass


def require(condition, message):
    if not condition:
        raise Failure(message)


def report(label, value):
    print(f"{label}: {json.dumps(value, sort_keys=True)}", flush=True)


def image(path):
    stat = path.stat()
    return stat.st_dev, stat.st_ino


def enable_child_subreaper():
    # The isolated OMP daemon detaches. Adopt it on launcher exit so teardown
    # can reap it without consulting or signaling any real OMP process.
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(36, 1, 0, 0, 0) != 0:  # PR_SET_CHILD_SUBREAPER
        raise OSError(ctypes.get_errno(), "set Linux child subreaper")


class Terminal:
    def __init__(self, name, argv, cwd, env):
        self.name = name
        self.output = bytearray()
        self.status = None
        self.pid, self.fd = pty.fork()
        if self.pid == 0:
            try:
                os.chdir(cwd)
                fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", 30, 100, 0, 0))
                os.execve(argv[0], argv, env)
            except OSError as error:
                print(error, file=sys.stderr, flush=True)
                os._exit(127)
        os.set_blocking(self.fd, False)

    def drain(self):
        try:
            chunk = os.read(self.fd, 65536)
        except BlockingIOError:
            return
        except OSError as error:
            if error.errno != errno.EIO:
                raise
            chunk = b""
        self.output.extend(chunk)
        del self.output[:-16384]
        if not chunk:
            self.close()

    def poll(self):
        if self.status is None:
            pid, status = os.waitpid(self.pid, os.WNOHANG)
            if pid:
                self.status = os.waitstatus_to_exitcode(status)
        return self.status

    def close(self):
        if self.fd is not None:
            os.close(self.fd)
            self.fd = None


@dataclass(frozen=True)
class Conversation:
    session_id: str
    path: Path
    cwd: Path
    profile: str


@dataclass(frozen=True)
class OpenedSession:
    conversation: Conversation
    terminal: Terminal
    registration: dict


class Smoke:
    def __init__(self, root, omp):
        self.root = root
        self.omp = omp
        self.home = root / "home"
        self.cwd = root / "project"
        self.installed = root / "bin/ompi"
        self.share = root / "share/omp-instance-control"
        self.observations = root / "observations.jsonl"
        self.terminals = []
        self.env = {
            "PATH": f"{root / 'bin'}:{omp.parent}:{os.defpath}",
            "HOME": str(self.home),
            "PI_CONFIG_DIR": "config",
            "TERM": "xterm-256color",
            "LANG": "C.UTF-8",
            "OMP_INSTANCE_CONTROL_OMP": str(omp),
            "RESTART_SMOKE_OBSERVATIONS": str(self.observations),
            "OMPI_USAGE": "0",
        }
        for key, name in {
            "XDG_CACHE_HOME": "cache", "XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data",
            "XDG_STATE_HOME": "state", "XDG_RUNTIME_DIR": "run", "OMP_DAEMON_DIR": "daemon",
            "TMPDIR": "tmp",
        }.items():
            path = root / name
            path.mkdir(mode=0o700)
            self.env[key] = str(path)
        for directory in (self.home, self.cwd, self.installed.parent, self.share.parent):
            directory.mkdir()
        for profile in ("default", PROFILE):
            agent = self.agent_dir(profile)
            (agent / "extensions").mkdir(parents=True)
            (agent / "extensions" / "restart-smoke.js").write_text(OBSERVER)
            # JSON is valid YAML. Use only a loopback sink and a deliberately fake key.
            (agent / "models.yml").write_text(json.dumps({"providers": {PROVIDER: {
                "baseUrl": "http://127.0.0.1:1/v1",
                "apiKey": "restart-smoke-not-a-credential",
                "api": "openai-completions",
                "models": [{"id": name} for name in ("fallback", "saved")],
            }}}))
            (agent / "config.yml").write_text(
                f"modelRoles:\n  default: {FALLBACK}\nstartup:\n  checkUpdate: false\nupdate:\n  auto: false\n"
            )

    def agent_dir(self, profile):
        config = self.home / "config"
        return (config if profile == "default" else config / "profiles" / profile) / "agent"

    def install(self, executable, label):
        source = (executable.parent.parent if executable.parent.name == "dist" else
                  executable.parent.parent / "share/omp-instance-control")
        require((source / "omp/index.js").is_file(), f"adapter not found next to {executable}: {source}")
        adapter = self.root / label
        adapter.mkdir()
        for name in ("omp", "cli", "linux", "protocol"):
            shutil.copytree(source / name, adapter / name)
        shutil.copy2(source / "package.json", adapter)
        link = self.share.with_name("new-adapter")
        link.symlink_to(adapter, target_is_directory=True)
        link.replace(self.share)
        staged = self.installed.with_name("new-ompi")
        shutil.copy2(executable, staged)
        staged.replace(self.installed)
        return self.version(self.installed, "control", "version").removeprefix("ompi ")

    def pause(self, duration):
        terminals = {terminal.fd: terminal for terminal in self.terminals if terminal.fd is not None}
        ready, _, _ = select.select(list(terminals), [], [], max(0, duration))
        for fd in ready:
            terminals[fd].drain()

    def command(self, argv, timeout=5):
        # Drain the live PTYs while the independent controller observes their exits/relaunches.
        with tempfile.TemporaryFile() as stdout, tempfile.TemporaryFile() as stderr:
            with subprocess.Popen(argv, cwd=self.cwd, env=self.env, stdin=subprocess.DEVNULL,
                                  stdout=stdout, stderr=stderr, start_new_session=True) as process:
                deadline = time.monotonic() + timeout
                try:
                    while process.poll() is None and time.monotonic() < deadline:
                        self.pause(min(0.05, deadline - time.monotonic()))
                    if process.poll() is None:
                        raise Failure(f"command timed out after {timeout}s: {argv}")
                finally:
                    if process.poll() is None:
                        process.kill()
                        process.wait(timeout=2)
                stdout.seek(0)
                stderr.seek(0)
                return process.returncode, stdout.read().decode(), stderr.read().decode()

    def version(self, *args):
        status, stdout, stderr = self.command(args)
        require(status == 0 and stdout.strip(), f"version probe failed for {args}: {stderr}")
        return stdout.strip()

    def control(self, action, *args, profile="default"):
        argv = [self.installed, "control", action, *args, "--profile", profile, "--json"]
        status, stdout, stderr = self.command(argv, RESTART_TIMEOUT if action == "restart" else 5)
        try:
            rows = json.loads(stdout)
        except json.JSONDecodeError as error:
            raise Failure(f"{action} did not return JSON (exit {status}): {stdout} {stderr}") from error
        return status, rows

    def wait(self, description, probe, terminals=()):
        deadline = time.monotonic() + START_TIMEOUT
        while time.monotonic() < deadline:
            for terminal in terminals:
                status = terminal.poll()
                require(status is None, f"{terminal.name} exited {status} while waiting for {description}")
            value = probe()
            if value is not None:
                return value
            self.pause(0.10)
        raise Failure(f"timed out waiting for {description}")

    def transcript(self, profile="default", model=MODEL):
        session_id = str(uuid.uuid4())
        cwd = self.cwd / session_id
        cwd.mkdir()
        timestamp = datetime.now(timezone.utc).isoformat(timespec="milliseconds")
        directory = self.agent_dir(profile) / "smoke-sessions"
        directory.mkdir(exist_ok=True)
        path = directory / f"{timestamp.replace(':', '-')}_{session_id}.jsonl"
        entries = [
            {"type": "session", "version": 3, "id": session_id, "timestamp": timestamp,
             "cwd": str(cwd)},
            {"type": "message", "id": "aaaa0001", "parentId": None, "timestamp": timestamp,
             "message": {"role": "user", "content": "Synthetic saved transcript, not a new turn.",
                         "timestamp": int(time.time() * 1000)}},
            {"type": "model_change", "id": "aaaa0002", "parentId": "aaaa0001",
             "timestamp": timestamp, "model": model},
        ]
        path.write_text("".join(json.dumps(entry) + "\n" for entry in entries))
        return Conversation(session_id, path, cwd, profile)

    def launch(self, name, conversation, selector):
        selected = conversation.session_id if selector == "--resume" else str(conversation.path)
        argv = [self.installed, "--profile", conversation.profile,
                f"--session-dir={conversation.path.parent}", selector, selected]
        terminal = Terminal(name, argv, conversation.cwd, self.env)
        self.terminals.append(terminal)
        return terminal

    def live(self, profile):
        status, rows = self.control("list", profile=profile)
        return [row["data"] for row in rows if row["status"] == "online"] if status == 0 else []

    def observe(self, label, conversation, data, model=MODEL):
        expected = {"sessionId": conversation.session_id, "sessionFile": str(conversation.path),
                    "cwd": str(conversation.cwd)}
        require(data.get("launcherManaged"), f"{label} is not launcher managed: {data}")
        require(all(data.get(key) == value for key, value in expected.items()),
                f"{label} did not resume {expected}: {data}")
        observations = [json.loads(line) for line in self.observations.read_text().splitlines()]
        matches = [entry for entry in observations if entry["pid"] == data["pid"]]
        require(len(matches) == 1,
                f"{label} expected one startup model observation from the configured profile for PID {data['pid']}: {matches}")
        observed = matches[0]
        report(label, {**observed, "instanceId": data["instanceId"], "native": data.get("native"),
                       "ompVersion": data.get("ompVersion"), "lastRestart": data.get("lastRestart")})
        expected.update(profile=conversation.profile, model=model)
        require(all(observed.get(key) == value for key, value in expected.items()),
                f"{label} startup mismatch: expected {expected}, got {observed}")

    def check_native(self, data, terminal, running, installed, running_image):
        versions = data.get("native") or {}
        require(versions.get("runningVersion") == running and versions.get("installedVersion") == installed,
                f"{terminal.name}: expected running {running}, installed {installed}; got {versions}")
        require(image(Path(f"/proc/{terminal.pid}/exe")) == running_image,
                f"{terminal.name}: running executable image did not match {running}")
        process_status = Path(f"/proc/{data['pid']}/status").read_text()
        parent_pid = next(line.split()[1] for line in process_status.splitlines() if line.startswith("PPid:"))
        require(int(parent_pid) == terminal.pid, f"{terminal.name}: OMP is not owned by its original PTY wrapper")

    def open(self, label, session, selector, version, model=MODEL):
        terminal = self.launch(label, session, selector)

        def find():
            return next((data for data in self.live(session.profile)
                         if data.get("sessionId") == session.session_id and
                         (data.get("native") or {}).get("installedVersion") == version), None)

        data = self.wait(label, find, [terminal])
        self.observe(label, session, data, model)
        self.check_native(data, terminal, version, version, image(self.installed))
        return OpenedSession(session, terminal, data)

    def exit_terminal(self, terminal):
        os.write(terminal.fd, b"\x04")  # Ctrl-D on an empty editor; never submit a turn.
        status = self.wait(f"{terminal.name} to exit", terminal.poll)
        require(status == 0, f"{terminal.name} did not exit cleanly: {status}")
        terminal.close()

    def run(self, candidate, previous, legacy_previous):
        report("OMP", self.version(self.omp, "--version"))
        candidate_version = self.restart_candidate_only(candidate)
        if previous is not None:
            self.restart_after_live_upgrade(previous, candidate, candidate_version)
        if legacy_previous is not None:
            self.refuse_legacy_restart(legacy_previous, candidate, candidate_version)

    def restart_candidate_only(self, candidate):
        # Arrange
        version = self.install(candidate, "candidate")
        report("candidate installed", version)
        first = self.transcript()
        second = self.transcript()
        control = self.transcript(PROFILE)
        resumed = self.open("candidate --resume UUID", first, "--resume", version)
        self.exit_terminal(resumed.terminal)
        targets = (
            self.open("candidate -r path", first, "-r", version),
            self.open("candidate second target", second, "-r", version),
        )
        named_control = self.open("candidate named control", control, "-r", version)
        original_image = image(self.installed)
        originals = {target.registration["instanceId"]: target for target in targets}

        # Act
        status, results = self.control("restart", "all")
        report(f"candidate restart all (exit {status})", results)

        # Assert
        self.check_restart_selection("candidate", results, originals)
        require(status == 0, f"candidate restart all failed (exit {status})")
        self.check_replacements("candidate", results, originals, version)
        self.check_named_control("candidate", named_control, version, version, original_image)

        for session in (*targets, named_control):
            self.exit_terminal(session.terminal)

        missing = self.transcript(model=f"{PROVIDER}/missing")
        fallback = self.open("unavailable saved model (fallback)", missing, "-r", version, model=FALLBACK)
        self.exit_terminal(fallback.terminal)
        return version

    def open_upgrade_sessions(self, previous_version):
        first = self.transcript()
        second = self.transcript()
        control = self.transcript(PROFILE)
        resumed = self.open("upgrade --resume UUID", first, "--resume", previous_version)
        self.exit_terminal(resumed.terminal)
        targets = (
            self.open("upgrade -r path", first, "-r", previous_version),
            self.open("upgrade second target", second, "-r", previous_version),
        )
        named_control = self.open("upgrade named control", control, "-r", previous_version)
        return targets, named_control

    def replace_live_install(self, candidate, candidate_version, previous_version, original_image, targets, named_control):
        installed_version = self.install(candidate, "replacement")
        require(installed_version == candidate_version,
                f"installed {installed_version}, expected {candidate_version}")
        installed_image = image(self.installed)
        require(installed_image != original_image, "candidate did not replace the installed executable")
        report("live install", {
            "oldVersion": previous_version,
            "installedVersion": installed_version,
            "oldImage": original_image,
            "installedImage": installed_image,
        })

        terminals = tuple(session.terminal for session in (*targets, named_control))
        for profile, sessions in (("default", targets), (PROFILE, (named_control,))):
            self.wait(f"{profile} live upgrade detection", lambda: self.detect_install(
                profile, sessions, previous_version, installed_version, original_image), terminals)

    def restart_after_live_upgrade(self, previous, candidate, candidate_version):
        # Arrange
        previous_version = self.install(previous, "previous")
        report("previous installed", previous_version)
        original_image = image(self.installed)
        targets, named_control = self.open_upgrade_sessions(previous_version)
        originals = {target.registration["instanceId"]: target for target in targets}
        require(all(target.registration["canRestart"] for target in targets),
                "supported predecessor must be restart-ready before upgrade")

        # Act
        self.replace_live_install(candidate, candidate_version, previous_version, original_image, targets, named_control)
        status, results = self.control("restart", "all")
        report(f"upgrade restart all (exit {status})", results)

        # Assert
        self.check_restart_selection("upgrade", results, originals)
        require(status == 0, f"supported upgrade restart all failed (exit {status})")
        self.check_replacements("upgrade", results, originals, candidate_version)
        self.check_named_control("upgrade", named_control, previous_version, candidate_version, original_image)

        for session in (*targets, named_control):
            self.exit_terminal(session.terminal)

    def refuse_legacy_restart(self, legacy_previous, candidate, candidate_version):
        # Arrange
        legacy_version = self.install(legacy_previous, "legacy")
        report("legacy installed", legacy_version)
        original_image = image(self.installed)
        targets, named_control = self.open_upgrade_sessions(legacy_version)
        originals = {target.registration["instanceId"]: target for target in targets}
        require(all(target.registration["canRestart"] is False for target in targets),
                "legacy fixture must lack wrapper restart before upgrade")

        # Act
        self.replace_live_install(candidate, candidate_version, legacy_version, original_image, targets, named_control)
        status, results = self.control("restart", "all")
        report(f"legacy restart all (exit {status})", results)

        # Assert
        self.check_restart_selection("legacy", results, originals)
        require(status == 1 and all(row.get("errorCode") == "WRAPPER_RESTART_UNAVAILABLE" and
                                    "start a fresh OMP session" in row.get("error", "") for row in results),
                f"expected migration refusal for both legacy targets (exit {status})")
        require(self.detect_install("default", targets, legacy_version, candidate_version, original_image),
                "migration refusal closed or changed an original target")
        report("upgrade migration required", [row["error"] for row in results])
        self.check_named_control("legacy", named_control, legacy_version, candidate_version, original_image)

        for session in (*targets, named_control):
            self.exit_terminal(session.terminal)

    def check_restart_selection(self, prefix, results, originals):
        require(len(results) == 2 and {row.get("instanceId") for row in results} == originals.keys(),
                f"{prefix} restart all did not select exactly its two targets")

    def check_replacements(self, prefix, results, originals, installed_version):
        replacements = self.live("default")
        fresh_ids = {data["instanceId"] for data in replacements}
        require(len(replacements) == len(fresh_ids) == 2 and not fresh_ids.intersection(originals),
                f"{prefix} expected exactly two fresh live launch IDs: {replacements}")

        for result in results:
            original_id = result["instanceId"]
            original = originals[original_id]
            require(result["status"] == "restarted", f"{prefix} restart not confirmed: {result}")
            replacement = result["data"]
            restart = replacement.get("lastRestart") or {}
            require(replacement.get("instanceId") in fresh_ids and
                    restart.get("previousInstanceId") == original_id and restart.get("operationId") and
                    replacement.get("scope") == original.registration.get("scope"),
                    f"{prefix} replacement not correlated to {original_id}: {replacement}")
            live = next(data for data in replacements if data["instanceId"] == replacement["instanceId"])
            require(live.get("lastRestart") == restart, f"{prefix} live correlation disappeared: {live}")
            self.observe(f"{prefix} batch replacement", original.conversation, live)
            self.check_native(live, original.terminal, installed_version, installed_version, image(self.installed))
            fresh_ids.remove(live["instanceId"])

    def check_named_control(self, prefix, control, running_version, installed_version, running_image):
        named = self.live(PROFILE)
        before = control.registration
        identity = ("instanceId", "sessionId", "sessionFile", "pid", "cwd", "scope", "lastRestart")
        require(len(named) == 1 and all(named[0].get(key) == before.get(key) for key in identity),
                f"{prefix} named control changed: before {before}, after {named}")
        self.check_native(named[0], control.terminal, running_version, installed_version, running_image)
        self.observe(f"{prefix} unchanged named control", control.conversation, named[0])

    def detect_install(self, profile, originals, running, installed, running_image):
        rows = self.live(profile)
        by_id = {data["instanceId"]: data for data in rows}
        if set(by_id) != {session.registration["instanceId"] for session in originals}:
            return None

        for session in originals:
            before = session.registration
            terminal = session.terminal
            data = by_id[before["instanceId"]]
            if (data.get("native") or {}).get("installedVersion") != installed:
                return None
            require(all(data.get(key) == before.get(key) for key in ("pid", "sessionId", "sessionFile", "cwd", "scope")),
                    f"{terminal.name} changed before explicit restart: {data}")
            self.check_native(data, terminal, running, installed, running_image)
            report(f"{terminal.name} before explicit upgrade", data["native"])
        return True

    def diagnostics(self):
        for terminal in self.terminals:
            if terminal.output:
                output = terminal.output[-4000:].decode(errors="replace")
                print(f"PTY {terminal.name}: {output!r}", file=sys.stderr)

    def cleanup(self):
        for terminal in self.terminals:
            terminal.close()
        # This is our dedicated process; only its own child processes (including
        # adopted detached descendants) are eligible for forced teardown.
        children_path = Path(f"/proc/self/task/{os.getpid()}/children")
        for sig, seconds in ((signal.SIGTERM, 2), (signal.SIGKILL, 2)):
            deadline = time.monotonic() + seconds
            while time.monotonic() < deadline:
                try:
                    while os.waitpid(-1, os.WNOHANG)[0]:
                        pass
                except ChildProcessError:
                    return
                for child in children_path.read_text().split():
                    try:
                        os.kill(int(child), sig)
                    except ProcessLookupError:
                        pass
                time.sleep(0.05)
        raise Failure("isolated subprocesses did not exit during bounded cleanup")


def executable(value):
    path = Path(value)
    if not path.is_absolute() or not path.is_file() or not os.access(path, os.X_OK):
        raise argparse.ArgumentTypeError(f"expected an absolute executable path, got {value}")
    return path


def stop(_sig, _frame):
    raise Failure("interrupted")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--omp", required=True, type=executable)
    parser.add_argument("--ompi", required=True, type=executable)
    upgrade = parser.add_mutually_exclusive_group()
    upgrade.add_argument("--previous", type=executable, help="Supported predecessor; restart must succeed")
    upgrade.add_argument("--legacy-previous", type=executable,
                         help="Upgrade-aware launcher without wrapper restart; migration must be refused")
    args = parser.parse_args()
    os.umask(0o077)
    signal.signal(signal.SIGTERM, stop)
    try:
        enable_child_subreaper()
        # Linux Unix socket paths are short; do not inherit a long runner TMPDIR.
        with tempfile.TemporaryDirectory(prefix="ompi-restart-", dir="/tmp") as directory:
            smoke = Smoke(Path(directory), args.omp)
            try:
                smoke.run(args.ompi, args.previous, args.legacy_previous)
            except (Failure, OSError, ValueError, KeyError, KeyboardInterrupt):
                smoke.diagnostics()
                raise
            finally:
                smoke.cleanup()
    except (Failure, OSError, ValueError, KeyError, KeyboardInterrupt) as error:
        print(f"FAIL: {error}", file=sys.stderr)
        return 1
    print("PASS: real OMP restart compatibility")
    return 0


if __name__ == "__main__":
    sys.exit(main())
