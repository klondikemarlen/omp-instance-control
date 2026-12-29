import fcntl
import hashlib
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path


SCRIPT = Path(__file__).resolve().parents[2] / "bin/publish"
PACKAGE = "omp-instance-control"
VERSION = "3.3.0"


# Use the real publisher and local Git. Stub the Ubuntu preparation, smoke and OBS boundaries.
OSC = """#!/usr/bin/env python3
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
    assert args[1:3] == ["--skip-local-service-run", "-m"] and len(args) == 4, args
    (fixture / "osc-commit-message").write_text(args[3])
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

PREPARER = r"""
set -euo pipefail
fixture=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
[[ $# == 4 ]]
repository=$1
source_sha=$2
release=$3

[[ $repository == "$TMPDIR/"*/repository ]]
[[ $release == "${repository%/*}/release" && ! -e $release ]]
[[ $(git -C "$repository" rev-parse --is-bare-repository) == true ]]
git -C "$repository" cat-file -e "$source_sha:debian/changelog"
printf '%s\n' "$source_sha" >> "$fixture/preparation-calls"

cp -a -- "$fixture/prepared-sources" "$release"
printf 'sha256:%064d\n' 0 > "$4"
if [[ -f $fixture/preparation-error ]]; then
  cat "$fixture/preparation-error" >&2
  exit 1
fi
"""


RESTART_GATE = r"""
set -euo pipefail
fixture=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
[[ $# == 5 && $1 == publish && -s $2 && $4 == 3.3.0 && $5 =~ ^sha256:0{64}$ ]]
[[ $3 == "$TMPDIR/"*/release/omp-instance-control_3.3.0.dsc ]]
cmp "$3" "$fixture/prepared-sources/omp-instance-control_3.3.0.dsc"
cmp "${3%.dsc}.tar.xz" "$fixture/prepared-sources/omp-instance-control_3.3.0.tar.xz"
printf '%s\n' "$4" >> "$fixture/restart-gate-calls"
if [[ -f $fixture/restart-gate-error ]]; then
  cat "$fixture/restart-gate-error" >&2
  exit 1
fi
"""


VERIFIER = """
import sys
from pathlib import Path

import release_verifier

def verify(version, expected, keyring, revision, source_id):
    fixture = Path(__file__).resolve().parents[2]
    assert keyring.stat().st_size > 0
    with (fixture / "signed-verifier-calls").open("a") as calls:
        print(version, *expected.values(), revision, source_id, file=calls)
    verification_error = fixture / "signed-verification-error"
    if verification_error.exists():
        sys.exit(verification_error.read_text())

release_verifier.verify = verify
release_verifier.main()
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
        bin_dir = self.fixture / "bin"
        bin_dir.mkdir()
        osc = bin_dir / "osc"
        osc.write_text(OSC)
        osc.chmod(0o700)

        self.scratch = self.fixture / "scratch"
        self.scratch.mkdir()
        self.checkout = self.fixture / "checkout"
        self.publisher = self.checkout / "bin/publish"
        self.publisher.parent.mkdir(parents=True)
        shutil.copy2(SCRIPT, self.publisher)
        (self.checkout / "debian").mkdir()
        dev = self.checkout / "dev"
        dev.mkdir()
        (dev / "prepare-publish-source").write_text(PREPARER)
        (dev / "check-restart-compatibility").write_text(RESTART_GATE)
        shutil.copy2(SCRIPT.parents[1] / "dev/verify-ubuntu-publication.py", dev / "release_verifier.py")
        shutil.copy2(SCRIPT.parents[1] / f"{PACKAGE}.sources", self.checkout)
        (dev / "verify-ubuntu-publication.py").write_text(VERIFIER)
        self.preparation_calls = self.fixture / "preparation-calls"
        self.restart_gate_calls = self.fixture / "restart-gate-calls"
        self.verifier_calls = self.fixture / "signed-verifier-calls"

        self.home = self.fixture / "home"
        self.home.mkdir()
        self.upstream = self.fixture / "upstream.git"
        self.environment = {
            "HOME": str(self.home),
            "PATH": f"{bin_dir}{os.pathsep}{os.environ['PATH']}",
            "TMPDIR": str(self.scratch),
            "GIT_ALLOW_PROTOCOL": "file",
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_COUNT": "1",
            "GIT_CONFIG_KEY_0": f"url.{self.upstream.as_uri()}.insteadOf",
            "GIT_CONFIG_VALUE_0": f"https://github.com/klondikemarlen/{PACKAGE}.git",
            "GIT_AUTHOR_NAME": "Release Fixture",
            "GIT_AUTHOR_EMAIL": "fixture@example.invalid",
            "GIT_COMMITTER_NAME": "Release Fixture",
            "GIT_COMMITTER_EMAIL": "fixture@example.invalid",
        }
        self.git("init", "--quiet", "--initial-branch=main")
        self.write_changelog(VERSION)
        self.git("add", "debian/changelog")
        self.git("commit", "--quiet", "-m", "Prepare stable release")
        self.release_sha = self.git("rev-parse", "HEAD")

        # Canonical main advances beyond the reviewed release selected by this checkout.
        self.write_changelog("3.3.0~trial1")
        self.git("commit", "--quiet", "-am", "Prepare trial release")
        self.git("clone", "--quiet", "--bare", str(self.checkout), str(self.upstream))
        self.git("switch", "--quiet", "--detach", self.release_sha)

        self.prepared = self.fixture / "prepared-sources"
        self.prepared.mkdir()
        self.tested = source_pair(VERSION)
        self.set_canonical(source_pair("3.2.1"))
        self.set_prepared_sources(self.tested)
        (self.fixture / "osc-commit-revision").write_text("3")
        self.set_obs_history("3.2.1")

    def git(self, *args):
        result = subprocess.run(
            ["git", "-C", str(self.checkout), *args],
            env=self.environment,
            capture_output=True,
            text=True,
            timeout=5,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stdout.strip()

    def write_changelog(self, version):
        (self.checkout / "debian/changelog").write_text(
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

    def set_prepared_sources(self, pair, *, source_sha=None):
        if source_sha is None:
            source_sha = self.release_sha
        manifest = f"# tested-source-sha: {source_sha}\n"
        for name, contents in self.tested.items():
            manifest += f"{hashlib.sha256(contents).hexdigest()}  {name}\n"
        (self.prepared / "SHA256SUMS").write_text(manifest)

        for name, contents in pair.items():
            (self.prepared / name).write_bytes(contents)

    def publish(self, *, commit=None, user_input=""):
        command = [str(self.publisher)]
        if commit is not None:
            command.append(commit)

        return subprocess.run(
            command,
            cwd=self.fixture,
            env=self.environment,
            capture_output=True,
            input=user_input,
            text=True,
            timeout=5,
        )

    def verifier_arguments(self, revision, srcmd5):
        hashes = [hashlib.sha256(contents).hexdigest() for contents in self.tested.values()]
        return f"{VERSION} {' '.join(hashes)} {revision} {srcmd5}"

    def test_missing_gpgv_stops_before_build_or_obs(self):
        tools = self.fixture / "bin"
        for tool in ("bash", "dirname", "git", "mkdir", "flock", "mktemp", "rm", "python3"):
            (tools / tool).symlink_to(shutil.which(tool))
        self.environment["PATH"] = str(tools)
        result = self.publish(commit=self.release_sha)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("gpgv", result.stderr)
        self.assertFalse(self.preparation_calls.exists())
        self.assertFalse((self.fixture / "osc-calls").exists())

    def test_missing_archive_key_stops_before_build_or_obs(self):
        (self.checkout / f"{PACKAGE}.sources").unlink()
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f"{PACKAGE}.sources", result.stderr)
        self.assertFalse(self.preparation_calls.exists())
        self.assertFalse((self.fixture / "osc-calls").exists())

    def test_invalid_armored_key_stops_before_build_or_obs(self):
        source = self.checkout / f"{PACKAGE}.sources"
        fields = source.read_text().split("-----BEGIN PGP PUBLIC KEY BLOCK-----")[0]
        source.write_text(fields + "-----BEGIN PGP PUBLIC KEY BLOCK-----\n .\n YWJj\n -----END PGP PUBLIC KEY BLOCK-----\n")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Nothing was submitted to OBS", result.stderr)
        self.assertFalse(self.preparation_calls.exists())
        self.assertFalse((self.fixture / "osc-calls").exists())

    def test_default_checkout_head_is_prepared_and_published_exactly_once(self):
        result = self.publish()

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.preparation_calls.read_text().splitlines(), [self.release_sha])
        self.assertEqual(self.restart_gate_calls.read_text().splitlines(), [VERSION])
        self.assertEqual(
            (self.fixture / "osc-commit-message").read_text(),
            f"Release {VERSION} from {self.release_sha}",
        )
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("3", "3" * 32),
        ])
        self.assertEqual({file.name: file.read_bytes() for file in self.canonical.iterdir()}, self.tested)
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_explicit_sha_overrides_checkout_head_from_outside_the_checkout(self):
        self.git("switch", "--quiet", "main")

        result = self.publish(commit=self.release_sha)

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.preparation_calls.read_text().splitlines(), [self.release_sha])
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("3", "3" * 32),
        ])

    def test_failed_restart_gate_leaves_canonical_sources_unchanged(self):
        (self.fixture / "restart-gate-error").write_text("Restart smoke found a host incompatibility.\n")

        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Restart smoke found a host incompatibility.", result.stderr)
        self.assertEqual(self.restart_gate_calls.read_text().splitlines(), [VERSION])
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines(), ["checkout", "api"])
        self.assertEqual({file.name: file.read_bytes() for file in self.canonical.iterdir()}, source_pair("3.2.1"))
        self.assertFalse(self.verifier_calls.exists())

    def test_same_version_with_identical_bytes_is_a_no_op(self):
        self.set_canonical(self.tested)
        result = self.publish()

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("2", "2" * 32),
        ])
        self.assertNotIn("commit", (self.fixture / "osc-calls").read_text().splitlines())
        self.assertFalse(self.restart_gate_calls.exists())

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

    def test_either_prepared_source_hash_mismatch_prevents_any_obs_command(self):
        for member in self.tested:
            with self.subTest(member=member):
                changed = dict(self.tested)
                changed[member] += b"changes after the source was tested"
                self.set_prepared_sources(changed)
                result = self.publish()

                self.assertNotEqual(result.returncode, 0)
                self.assertIn("does not match the requested commit and both source digests", result.stderr)
                self.assertFalse((self.fixture / "osc-calls").exists())
                self.assertFalse(self.verifier_calls.exists())
                self.assertEqual(list(self.scratch.iterdir()), [])

    def test_manifest_must_identify_the_requested_commit_even_when_the_digests_match(self):
        self.set_prepared_sources(self.tested, source_sha="b" * 40)
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("does not match the requested commit and both source digests", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_prepared_source_members_must_be_regular_files(self):
        descriptor = self.prepared / f"{PACKAGE}_{VERSION}.dsc"
        descriptor.unlink()
        descriptor.symlink_to("SHA256SUMS")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Missing expected regular file", result.stderr)
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_failed_preparation_never_contacts_obs_even_with_a_valid_source_pair(self):
        (self.fixture / "preparation-error").write_text("Ubuntu source checks failed.\n")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Could not prepare tested Ubuntu sources", result.stderr)
        self.assertEqual(self.preparation_calls.read_text().splitlines(), [self.release_sha])
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_non_phony_test_recipe_failure_stops_publication_when_test_directory_exists(self):
        self.git("switch", "--quiet", "main")
        self.write_changelog(VERSION)
        (self.checkout / "go.mod").write_text("module example.org/release-fixture\n")
        (self.checkout / "test").mkdir()
        (self.checkout / "test/fail.sh").write_text("echo 'release regression failed' >&2\nexit 73\n")
        (self.checkout / "Makefile").write_text("test:\n\t@sh test/fail.sh\n")
        self.git("add", "debian/changelog", "go.mod", "Makefile", "test/fail.sh")
        self.git("commit", "--quiet", "-m", "Select a release with a failing non-phony test")
        self.git("push", "--quiet", str(self.upstream), "main")

        # Run the real source builder directly rather than starting Docker inside the test.
        dev = self.checkout / "dev"
        shutil.copy2(SCRIPT.parents[1] / "dev/prepare-ubuntu-source.py", dev)
        (dev / "prepare-publish-source").write_text(
            'exec python3 "$(dirname "$0")/prepare-ubuntu-source.py" "$3" "$1" "$2"\n'
        )
        # The builder's private HOME must not require a user's Go version manager.
        go_root = subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()
        self.environment["PATH"] = f"{go_root}/bin{os.pathsep}{self.environment['PATH']}"

        result = self.publish()

        self.assertIn("release regression failed", result.stderr)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.fixture / "osc-calls").exists())

    def test_refuses_an_invalid_explicit_sha_before_running_git(self):
        git_trace = self.fixture / "git-trace"
        self.environment["GIT_TRACE"] = str(git_trace)

        result = self.publish(commit="latest")

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Expected a full 40-character Git commit SHA", result.stderr)
        self.assertFalse(git_trace.exists())
        self.assertFalse(self.preparation_calls.exists())
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_a_merge_second_parent_is_not_publishable(self):
        self.git("switch", "--quiet", "-c", "topic", self.release_sha)
        self.git("commit", "--quiet", "--allow-empty", "-m", "Topic")
        self.git("switch", "--quiet", "main")
        self.git("merge", "--quiet", "--no-ff", "--no-edit", "topic")
        self.git("push", "--quiet", str(self.upstream), "main")
        self.git("switch", "--quiet", "topic")

        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("requested commit is not on canonical main", result.stderr)
        self.assertFalse(self.preparation_calls.exists())
        self.assertFalse((self.fixture / "osc-calls").exists())
        self.assertFalse(self.verifier_calls.exists())
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_the_tested_commit_must_have_a_stable_debian_version(self):
        self.git("switch", "--quiet", "main")
        result = self.publish()

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Expected a stable X.Y.Z Debian version", result.stderr)
        self.assertFalse(self.preparation_calls.exists())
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
        self.assertFalse(self.preparation_calls.exists())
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
        self.git("switch", "--quiet", "main")

        retry = self.publish(commit=self.release_sha)

        self.assertEqual(retry.returncode, 0, retry.stderr)
        self.assertEqual(self.restart_gate_calls.read_text().splitlines(), [VERSION])
        self.assertEqual(self.verifier_calls.read_text().splitlines(), [
            self.verifier_arguments("3", "3" * 32),
            self.verifier_arguments("3", "3" * 32),
        ])
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)


if __name__ == "__main__":
    unittest.main()
