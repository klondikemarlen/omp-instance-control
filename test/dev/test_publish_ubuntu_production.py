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
        sys.stdout.write((fixture / "main-history").read_text())
    else:
        assert args == ["show", f"{'a' * 40}:debian/changelog"], args
        sys.stdout.write((fixture / "debian-changelog").read_text())
    sys.exit()

if client.name == "gh":
    workflow_api = [
        "api", "--hostname", "github.com", "--method", "GET",
        f"repos/{repo}/actions/workflows/prepare-obs-source.yml/runs",
    ]
    if args[:len(workflow_api)] == workflow_api:
        query = args[len(workflow_api):]
        if query == ["-f", "branch=main", "-f", "event=push", "-f", f"head_sha={sha}", "-f", "status=success"]:
            response = fixture / "workflow-runs.json"
        else:
            assert query[:-1] == ["-f", "per_page=100", "-f"], args
            assert query[-1] in ("page=1", "page=2", "page=3"), args
            response = fixture / query[-1]
            if (fixture / "workflow-list-error").exists():
                sys.exit("HTTP 503: workflow list unavailable")
        print(response.read_text())
        sys.exit()

    assert args[:-1] == [
        "run", "download", "91", "--repo", f"github.com/{repo}",
        "--name", f"tested-ubuntu-source-{sha}-2", "--dir",
    ], args
    artifact = fixture / "artifact"
    if not artifact.is_dir():
        sys.exit("artifact no longer available")

    shutil.copytree(artifact, Path(args[-1]), dirs_exist_ok=True, symlinks=True)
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
    login_reply = fixture / "osc-login-reply"
    if login_reply.exists():
        assert input("Local osc login prompt: ") == login_reply.read_text()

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
    commit_error = fixture / "osc-commit-error"
    if commit_error.exists():
        sys.exit(commit_error.read_text())

    shutil.rmtree(current)
    shutil.copytree(Path.cwd(), current, ignore=shutil.ignore_patterns(".osc"))
    next_rev = (fixture / "osc-commit-revision").read_text()
    revision.write_text(next_rev)
    (Path.cwd() / ".osc/_files").write_text(directory(next_rev))
elif args == ["api", f"{source}/_history"]:
    sys.stdout.write((fixture / "obs-history.xml").read_text())
elif args == ["api", f"{source}?rev=latest"]:
    print(directory(revision.read_text()))
elif command == "api":
    path, pin = args[1].split("?rev=")
    assert path.startswith(source + "/") and pin == revision.read_text() * 32
    filename = path.split("/")[-1]
    pinned_file = fixture / "obs-pinned-files" / pin / filename
    if not pinned_file.exists():
        pinned_file = current / filename
    sys.stdout.buffer.write(pinned_file.read_bytes())
else:
    raise AssertionError(args)
"""

VERIFIER = """
import sys
from pathlib import Path

fixture = Path(__file__).parent.parent
with (fixture / "signed-verifier-calls").open("a") as calls:
    print(*sys.argv[1:], file=calls)
verification_error = fixture / "signed-verification-error"
if verification_error.exists():
    sys.exit(verification_error.read_text())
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
        (self.fixture / "main-history").write_text(f"{SOURCE_SHA}\n")
        (self.fixture / "osc-commit-revision").write_text("3")
        self.write_changelog(VERSION)
        self.set_obs_history("3.2.1")
        self.set_workflow_run()

    def write_changelog(self, version):
        (self.fixture / "debian-changelog").write_text(
            f"{PACKAGE} ({version}) unstable; urgency=medium\n"
            "\n"
            "  * Release.\n"
            "\n"
            " -- Maintainer <maintainer@example.org>  Mon, 30 Nov 2026 00:00:00 +0000\n"
        )

    def set_obs_history(self, *versions):
        revisions = "".join(f"<revision><version>{version}</version></revision>" for version in versions)
        (self.fixture / "obs-history.xml").write_text(f"<revisionlist>{revisions}</revisionlist>")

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

    def workflow_run(self, **overrides):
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
        run.update(overrides)
        return run

    def set_workflow_run(self, **overrides):
        (self.fixture / "workflow-runs.json").write_text(json.dumps({
            "workflow_runs": [self.workflow_run(**overrides)],
        }))

    def publish(self, *, commit=SOURCE_SHA, user_input=""):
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

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Refusing to replace version", result.stderr)
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])
        self.assertEqual({file.name: file.read_bytes() for file in self.canonical.iterdir()}, changed)
        self.assertNotIn("commit", (self.fixture / "osc-calls").read_text().splitlines())

    def test_a_previous_newer_revision_blocks_submission_even_after_rollback(self):
        self.set_obs_history("3.4.0", "3.2.1")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("canonical OBS has already reached 3.4.0", result.stderr)
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])
        self.assertEqual((self.fixture / "revision").read_text(), "2")

    def test_a_historical_version_cannot_be_reintroduced_after_rollback(self):
        self.set_obs_history("3.3.0", "3.2.1")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Refusing to republish historical version", result.stderr)
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])
        self.assertEqual((self.fixture / "revision").read_text(), "2")

    def test_either_artifact_hash_mismatch_prevents_any_obs_command(self):
        for member in self.tested:
            with self.subTest(member=member):
                changed = dict(self.tested)
                changed[member] += b"changes after the source was tested"
                self.set_artifact(changed)
                result = self.publish()

                self.assertNotEqual(result.returncode, 0)
                self.assertIn("does not match the requested commit and both source digests", result.stderr)
                self.assertFalse((self.fixture / "osc-calls").exists())
                self.assertFalse(self.verifier_calls.exists())
                self.assertEqual(list(self.scratch.iterdir()), [])

    def test_manifest_must_identify_the_requested_commit_even_when_the_digests_match(self):
        self.set_artifact(self.tested, source_sha="b" * 40)
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("does not match the requested commit and both source digests", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_source_artifact_members_must_be_regular_files(self):
        self.set_artifact(self.tested, symlink_name=f"{PACKAGE}_{VERSION}.dsc")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Missing expected regular file", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_expired_artifact_is_not_built_locally(self):
        shutil.rmtree(self.artifact)
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("GitHub run 91 attempt 2. The artifact may have expired", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_requires_a_full_commit_sha_instead_of_inferring_latest(self):
        result = self.publish(commit="latest")

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Expected a full 40-character Git commit SHA", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def set_empty_run_search(self):
        (self.fixture / "workflow-runs.json").write_text('{"workflow_runs": []}')

    def set_run_page(self, page, runs):
        (self.fixture / f"page={page}").write_text(json.dumps({
            "workflow_runs": runs,
        }))

    def test_empty_search_can_publish_the_exact_run_from_a_later_page(self):
        self.set_empty_run_search()
        self.set_run_page(1, [self.workflow_run(id=i, head_sha="b" * 40) for i in range(200, 300)])
        self.set_run_page(2, [
            self.workflow_run(id=93, conclusion="failure"),
            self.workflow_run(id=92, event="pull_request"),
            self.workflow_run(),
        ])

        result = self.publish()

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("3", "3" * 32),
        ])

    def test_empty_search_with_only_another_commit_never_contacts_obs(self):
        self.set_empty_run_search()
        self.set_run_page(1, [self.workflow_run(head_sha="b" * 40)])

        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("No successful Ubuntu source test run on main", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())

    def test_run_list_error_is_not_treated_as_a_missing_run(self):
        self.set_empty_run_search()
        (self.fixture / "workflow-list-error").touch()

        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Could not read GitHub's test runs", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())

    def test_missing_commit_in_three_full_pages_refuses_publication(self):
        self.set_empty_run_search()
        for page in range(1, 4):
            self.set_run_page(page, [
                self.workflow_run(id=400 - 100 * (page - 1) - i, head_sha="b" * 40)
                for i in range(100)
            ])

        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("No successful Ubuntu source test run on main", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())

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
                self.set_workflow_run(**{field: invalid_value})
                result = self.publish()

                self.assertNotEqual(result.returncode, 0)
                self.assertIn("No successful Ubuntu source test run on main", result.stderr)
                self.assertFalse((self.fixture / "osc-calls").exists())
                self.assertFalse(self.verifier_calls.exists())
                self.assertEqual(list(self.scratch.iterdir()), [])

    def test_a_commit_outside_canonical_main_is_not_publishable(self):
        (self.fixture / "main-history").write_text(f"{'b' * 40}\n")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("requested commit is not on canonical main", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_the_tested_commit_must_have_a_stable_debian_version(self):
        self.write_changelog("3.3.0~trial1")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Expected a stable X.Y.Z Debian version", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_a_concurrent_local_publisher_cannot_submit_sources(self):
        lock_dir = self.home / ".cache/omp-instance-control/publish.lock"
        lock_dir.mkdir(parents=True)
        lock = os.open(lock_dir, os.O_RDONLY)
        self.addCleanup(os.close, lock)
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Could not lock local publishing", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_outdated_checkout_is_not_retried_or_reported_as_success(self):
        (self.fixture / "osc-commit-error").write_text("checkout outdated")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("checkout may be outdated", result.stderr)
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])
        self.assertEqual((self.fixture / "revision").read_text(), "2")
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)

    def test_intervening_revision_is_not_certified_for_publication(self):
        (self.fixture / "osc-commit-revision").write_text("4")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("A concurrent OBS revision intervened", result.stderr)
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_changed_readback_is_not_certified_for_publication(self):
        pinned_files = self.fixture / "obs-pinned-files" / ("3" * 32)
        pinned_files.mkdir(parents=True)
        (pinned_files / f"{PACKAGE}_{VERSION}.tar.xz").write_bytes(b"changed published source")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Committed OBS source bytes do not match the tested source pair", result.stderr)
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_allows_a_normal_interactive_osc_login(self):
        (self.fixture / "osc-login-reply").write_text("fixture reply")
        result = self.publish(user_input="fixture reply\n")

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("Local osc login prompt:", result.stdout)

    def test_an_unverified_apt_package_can_be_rechecked_without_resubmission(self):
        verification_error = self.fixture / "signed-verification-error"
        verification_error.write_text("No signed APT package yet")
        first_attempt = self.publish()
        self.assertNotEqual(first_attempt.returncode, 0)
        self.assertIn("Ubuntu APT publication was not verified", first_attempt.stderr)
        self.assertEqual(list(self.scratch.iterdir()), [])

        verification_error.unlink()
        retry = self.publish()

        self.assertEqual(retry.returncode, 0, retry.stderr)
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("3", "3" * 32),
            self.verifier_arguments("3", "3" * 32),
        ])
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)


if __name__ == "__main__":
    unittest.main()
