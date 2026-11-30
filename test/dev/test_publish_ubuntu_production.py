import fcntl
import hashlib
import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path


SCRIPT = Path(__file__).resolve().parents[2] / "bin/publish"
PACKAGE = "omp-instance-control"
VERSION = "3.3.0"
SOURCE_SHA = "a" * 40

# Deliberately use the CLI boundary. No GitHub runs, artifacts, or OBS credentials are real.
CLIENT = """#!/usr/bin/env python3
import os
import shutil
import sys
from pathlib import Path

client = Path(sys.argv[0])
fixture = client.parent.parent
args = sys.argv[1:]
package = "omp-instance-control"
project = f"home:klondikemarlen:{package}"
source = f"/source/{project}/{package}"
api = "https://api.opensuse.org"
repo = f"klondikemarlen/{package}"
sha = "a" * 40
mode = (fixture / "mode").read_text()

if client.name == "git":
    repository = fixture / "scratch"
    if args[:3] == ["init", "--bare", "--quiet"]:
        assert Path(args[3]).parent.parent == repository, args
        Path(args[3]).mkdir()
        sys.exit()

    assert args[0] == "-C" and Path(args[1]).is_dir(), args
    args = args[2:]
    if args == [
        "fetch",
        "--no-tags",
        f"https://github.com/klondikemarlen/{package}.git",
        "refs/heads/main:refs/heads/main",
    ]:
        pass
    elif args == ["rev-list", "--first-parent", "refs/heads/main"]:
        main_commit = "b" if mode == "off-main" else "a"
        print(main_commit * 40)
    else:
        assert args == ["show", f"{'a' * 40}:debian/changelog"], args
        debian_version = "3.3.0~trial1" if mode == "unsupported-changelog" else "3.3.0"
        print(f"{package} ({debian_version}) unstable; urgency=medium\\n\\n  * Release.\\n\\n -- Maintainer <maintainer@example.org>  Mon, 30 Nov 2026 00:00:00 +0000")
    sys.exit()

if client.name == "gh":
    if args == [
        "api", "--hostname", "github.com", "--method", "GET",
        f"repos/{repo}/actions/workflows/prepare-obs-source.yml/runs",
        "-f", "branch=main", "-f", "event=push", "-f", f"head_sha={sha}", "-f", "status=success",
    ]:
        print((fixture / "workflow-runs.json").read_text())
        sys.exit()

    assert args[:-1] == [
        "run", "download", "91", "--repo", f"github.com/{repo}",
        "--name", f"tested-ubuntu-source-{sha}-2", "--dir",
    ], args
    if mode == "expired-artifact":
        sys.exit("artifact no longer available")

    shutil.copytree(fixture / "artifact", Path(args[-1]), dirs_exist_ok=True, symlinks=True)
    sys.exit()

assert args[:2] == ["-A", api], args
assert os.environ["HOME"] == str(fixture / "home")
args = args[2:]
command = args[0]
current = fixture / "canonical"
revision = fixture / "revision"

with (fixture / "osc-calls").open("a") as calls:
    print(command, file=calls)


def directory(rev):
    return f'<directory name="{package}" rev="{rev}" srcmd5="{str(rev)[-1] * 32}" />'


if command == "checkout":
    assert args[1:3] == ["--unexpand-link", "--output-dir"] and args[4:] == [project, package], args
    if mode == "interactive-login":
        assert input("Local osc login prompt: ") == "fixture reply"

    worktree = Path(args[3])
    shutil.copytree(current, worktree)
    (worktree / ".osc").mkdir()
    (worktree / ".osc/_files").write_text(directory(revision.read_text()))
elif command == "rm":
    assert set(args[1:]) == {file.name for file in current.iterdir()}
    for filename in args[1:]:
        Path(filename).unlink()
elif command == "add":
    assert set(args[1:]) == {f"{package}_3.3.0.dsc", f"{package}_3.3.0.tar.xz"}
    assert all(Path(filename).is_file() for filename in args[1:])
elif command == "commit":
    assert args[1:] == ["--skip-local-service-run", "-m", f"Release 3.3.0 from {'a' * 40}"], args
    if mode == "outdated":
        print("checkout outdated", file=sys.stderr)
        sys.exit(1)
    shutil.rmtree(current)
    shutil.copytree(Path.cwd(), current, ignore=shutil.ignore_patterns(".osc"))
    next_rev = "4" if mode == "intervening" else "3"
    revision.write_text(next_rev)
    (Path.cwd() / ".osc/_files").write_text(directory(next_rev))
elif args == ["api", f"{source}/_history"]:
    version = {
        "historical-newer": "3.4.0",
        "historical-equal": "3.3.0",
    }.get(mode, "3.2.1")
    print(f"<revisionlist><revision><version>{version}</version></revision></revisionlist>")
elif args == ["api", f"{source}?rev=latest"]:
    print(directory(revision.read_text()))
elif command == "api":
    path, pin = args[1].split("?rev=")
    assert path.startswith(source + "/") and pin == revision.read_text() * 32
    filename = path.split("/")[-1]
    content = (current / filename).read_bytes()
    if mode == "bad-readback" and filename.endswith(".tar.xz"):
        content += b"changed"
    sys.stdout.buffer.write(content)
else:
    raise AssertionError(args)
"""

VERIFIER = """
import sys
from pathlib import Path

fixture = Path(__file__).parent.parent
with (fixture / "signed-verifier-calls").open("a") as calls:
    print(*sys.argv[1:], file=calls)
if (fixture / "mode").read_text() == "unverified-apt":
    sys.exit("No signed APT package yet")
"""


def source_pair(version):
    return {
        f"{PACKAGE}_{version}.dsc": f"Source: {PACKAGE}\nVersion: {version}\n".encode(),
        f"{PACKAGE}_{version}.tar.xz": f"Release {version}".encode(),
    }


class ProductionPublicationTest(unittest.TestCase):
    def setUp(self):
        self.fixture = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.canonical = self.fixture / "canonical"
        self.canonical.mkdir()
        self.bin = self.fixture / "bin"
        self.bin.mkdir()
        self.scratch = self.fixture / "scratch"
        self.scratch.mkdir()
        for name in ("git", "gh", "osc"):
            executable = self.bin / name
            executable.write_text(CLIENT)
            executable.chmod(0o700)
        self.publisher = self.bin / "publish"
        shutil.copy2(SCRIPT, self.publisher)
        self.home = self.fixture / "home"
        self.home.mkdir()
        dev = self.fixture / "dev"
        dev.mkdir()
        (dev / "verify-ubuntu-publication.py").write_text(VERIFIER)
        self.verifier_calls = self.fixture / "signed-verifier-calls"
        self.artifact = self.fixture / "artifact"
        self.artifact.mkdir()

        self.tested = source_pair(VERSION)
        self.set_canonical(source_pair("3.2.1"))
        self.set_artifact(self.tested)

    def set_canonical(self, pair):
        for file in self.canonical.iterdir():
            file.unlink()
        for name, contents in pair.items():
            (self.canonical / name).write_bytes(contents)
        (self.fixture / "revision").write_text("2")

    def set_artifact(self, pair, *, source_sha=SOURCE_SHA, symlink_name=None):
        manifest = f"# tested-source-sha: {source_sha}\n"
        for name, contents in self.tested.items():
            manifest += f"{hashlib.sha256(contents).hexdigest()}  {name}\n"
        (self.artifact / "SHA256SUMS").write_text(manifest)
        for name, contents in pair.items():
            file = self.artifact / name
            if name == symlink_name:
                file.unlink()
                file.symlink_to("SHA256SUMS")
            else:
                file.write_bytes(contents)

    def publish(self, mode="", *, commit=SOURCE_SHA, user_input="", run_overrides=None):
        (self.fixture / "mode").write_text(mode)
        repository = {
            "full_name": f"klondikemarlen/{PACKAGE}",
        }
        run = {
            "id": 91,
            "run_attempt": 2,
            "repository": repository,
            "head_repository": repository,
            "path": ".github/workflows/prepare-obs-source.yml",
            "head_branch": "main",
            "head_sha": SOURCE_SHA,
            "event": "push",
            "status": "completed",
            "conclusion": "success",
        }
        if run_overrides is not None:
            run.update(run_overrides)
        (self.fixture / "workflow-runs.json").write_text(json.dumps({
            "workflow_runs": [run],
        }))
        environment = {
            "HOME": str(self.home),
            "PATH": f"{self.bin}{os.pathsep}{os.environ['PATH']}",
            "TMPDIR": str(self.scratch),
        }
        return subprocess.run(
            [str(self.publisher), commit],
            cwd=self.fixture,
            env=environment,
            capture_output=True,
            input=user_input,
            text=True,
            timeout=5,
        )

    def assert_rejected(self, result, reason):
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(reason, result.stderr)
        self.assertEqual(list(self.scratch.iterdir()), [])

    def assert_not_verified(self, result, reason):
        self.assert_rejected(result, reason)
        self.assertFalse(self.verifier_calls.exists())

    def assert_rejected_before_obs(self, result, reason):
        self.assert_not_verified(result, reason)
        self.assertFalse((self.fixture / "osc-calls").exists())

    def verifier_arguments(self, revision, srcmd5):
        hashes = [hashlib.sha256(contents).hexdigest() for contents in self.tested.values()]
        return f"{VERSION} {' '.join(hashes)} {revision} {srcmd5}"

    def test_commits_once_and_reads_back_the_exact_pair(self):
        result = self.publish()

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("3", "3" * 32),
        ])
        self.assertEqual({file.name: file.read_bytes() for file in self.canonical.iterdir()}, self.tested)
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_same_version_with_identical_bytes_is_a_no_op(self):
        self.set_canonical(self.tested)
        result = self.publish()

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("2", "2" * 32),
        ])
        self.assertNotIn("commit", (self.fixture / "osc-calls").read_text().splitlines())

    def test_same_version_with_changed_bytes_cannot_be_replaced(self):
        changed = dict(self.tested)
        changed[f"{PACKAGE}_3.3.0.tar.xz"] = b"older bytes for this version"
        self.set_canonical(changed)
        result = self.publish()

        self.assert_not_verified(result, "Refusing to replace version")
        self.assertEqual({file.name: file.read_bytes() for file in self.canonical.iterdir()}, changed)
        self.assertNotIn("commit", (self.fixture / "osc-calls").read_text().splitlines())

    def test_a_previous_newer_revision_blocks_submission_even_after_rollback(self):
        result = self.publish("historical-newer")

        self.assert_not_verified(result, "canonical OBS has already reached 3.4.0")
        self.assertEqual((self.fixture / "revision").read_text(), "2")

    def test_a_historical_version_cannot_be_reintroduced_after_rollback(self):
        result = self.publish("historical-equal")

        self.assert_not_verified(result, "Refusing to republish historical version")
        self.assertEqual((self.fixture / "revision").read_text(), "2")

    def test_either_artifact_hash_mismatch_prevents_any_obs_command(self):
        for member in self.tested:
            with self.subTest(member=member):
                changed = dict(self.tested)
                changed[member] += b"changes after the source was tested"
                self.set_artifact(changed)
                result = self.publish()

                self.assert_rejected_before_obs(result, "does not match the requested commit and both source digests")

    def test_manifest_must_identify_the_requested_commit_even_when_the_digests_match(self):
        self.set_artifact(self.tested, source_sha="b" * 40)
        result = self.publish()

        self.assert_rejected_before_obs(result, "does not match the requested commit and both source digests")

    def test_source_artifact_members_must_be_regular_files(self):
        self.set_artifact(self.tested, symlink_name=f"{PACKAGE}_{VERSION}.dsc")
        result = self.publish()

        self.assert_rejected_before_obs(result, "Missing expected regular file")

    def test_expired_artifact_is_not_built_locally(self):
        result = self.publish("expired-artifact")

        self.assert_rejected_before_obs(result, "GitHub run 91 attempt 2. The artifact may have expired")

    def test_requires_a_full_commit_sha_instead_of_inferring_latest(self):
        result = self.publish(commit="latest")

        self.assert_rejected_before_obs(result, "Expected a full 40-character Git commit SHA")

    def test_unrelated_or_unsuccessful_runs_cannot_supply_the_artifact(self):
        invalid_fields = {
            "id": 0,
            "run_attempt": None,
            "repository": {
                "full_name": f"another-owner/{PACKAGE}",
            },
            "head_repository": {
                "full_name": f"another-owner/{PACKAGE}",
            },
            "path": ".github/workflows/another-workflow.yml",
            "head_branch": "another-branch",
            "head_sha": "b" * 40,
            "event": "workflow_dispatch",
            "status": "in_progress",
            "conclusion": "failure",
        }
        for field, invalid_value in invalid_fields.items():
            with self.subTest(field=field):
                result = self.publish(run_overrides={field: invalid_value})

                self.assert_rejected_before_obs(result, "No successful Ubuntu source test run on main")

    def test_a_commit_outside_canonical_main_is_not_publishable(self):
        result = self.publish("off-main")

        self.assert_rejected_before_obs(result, "requested commit is not on canonical main")

    def test_the_tested_commit_must_have_a_stable_debian_version(self):
        result = self.publish("unsupported-changelog")

        self.assert_rejected_before_obs(result, "Expected a stable X.Y.Z Debian version")

    def test_a_concurrent_local_publisher_cannot_submit_sources(self):
        lock_dir = self.home / ".cache/omp-instance-control/publish.lock"
        lock_dir.mkdir(parents=True)
        lock = os.open(lock_dir, os.O_RDONLY)
        self.addCleanup(os.close, lock)
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        result = self.publish()

        self.assert_rejected_before_obs(result, "Could not lock local publishing")

    def test_outdated_checkout_is_not_retried_or_reported_as_success(self):
        result = self.publish("outdated")

        self.assert_not_verified(result, "checkout may be outdated")
        self.assertEqual((self.fixture / "revision").read_text(), "2")
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)

    def test_intervening_revision_is_not_certified_for_publication(self):
        result = self.publish("intervening")

        self.assert_not_verified(result, "A concurrent OBS revision intervened")

    def test_changed_readback_is_not_certified_for_publication(self):
        result = self.publish("bad-readback")

        self.assert_not_verified(result, "Committed OBS source bytes do not match the tested source pair")

    def test_allows_a_normal_interactive_osc_login(self):
        result = self.publish("interactive-login", user_input="fixture reply\n")

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("Local osc login prompt:", result.stdout)

    def test_an_unverified_apt_package_can_be_rechecked_without_resubmission(self):
        first_attempt = self.publish("unverified-apt")
        self.assert_rejected(first_attempt, "Ubuntu APT publication was not verified")

        retry = self.publish()

        self.assertEqual(retry.returncode, 0, retry.stderr)
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("3", "3" * 32),
            self.verifier_arguments("3", "3" * 32),
        ])
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)


if __name__ == "__main__":
    unittest.main()
