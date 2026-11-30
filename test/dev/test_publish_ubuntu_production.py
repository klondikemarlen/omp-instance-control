import hashlib
import io
import os
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path


SCRIPT = Path(__file__).resolve().parents[2] / ".github/scripts/publish-ubuntu-production.sh"
PACKAGE = "omp-instance-control"
TAG = "v3.3.0"
SOURCE_SHA = "a" * 40
PASSWORD = "isolated-test-password"

# Deliberately use the CLI boundary. No GitHub, OBS, credentials, or release tags are real.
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

if client.name == "git":
    if args == ["fetch", "--no-tags", "origin", "refs/tags/v3.3.0"]:
        pass
    elif args == ["rev-parse", "--verify", "FETCH_HEAD^{commit}"]:
        mode = (fixture / "mode").read_text()
        print(("b" if mode == "moved-tag" else "a") * 40)
    else:
        assert args == ["show", f"{'a' * 40}:debian/changelog"], args
        print(f"{package} (3.3.0) unstable; urgency=medium\\n\\n  * Release.\\n\\n -- Release Bot <bot@example.org>  Mon, 30 Nov 2026 00:00:00 +0000")
    sys.exit()

assert "OBS_TESTED_RELEASE_PASSWORD" not in os.environ
if client.name == "gh":
    assert args[:-1] == ["release", "download", "v3.3.0", "--repo", f"klondikemarlen/{package}", "--pattern", "ubuntu-source.tar", "--dir"], args
    shutil.copy(fixture / "bundle.tar", Path(args[-1]) / "ubuntu-source.tar")
    sys.exit()

assert args[:2] == ["--no-keyring", "--config"] and args[3:5] == ["-A", api], args
config = Path(args[2])
assert config.stat().st_mode & 0o777 == 0o600
assert "pass = isolated-test-password" in config.read_text()
args = args[5:]
command = args[0]
current = fixture / "canonical"
revision = fixture / "revision"
mode = (fixture / "mode").read_text()

with (fixture / "osc-calls").open("a") as calls:
    print(command, file=calls)


def directory(rev):
    return f'<directory name="{package}" rev="{rev}" srcmd5="{str(rev)[-1] * 32}" />'


if command == "checkout":
    assert args[1:3] == ["--unexpand-link", "--output-dir"] and args[4:] == [project, package], args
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
        print("checkout outdated; local config pass = isolated-test-password", file=sys.stderr)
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

        self.tested = source_pair("3.3.0")
        self.previous = source_pair("3.2.1")
        self.set_canonical(self.previous)
        self.set_bundle(self.tested)
        self.output = self.fixture / "outputs"

    def set_canonical(self, pair):
        for file in self.canonical.iterdir():
            file.unlink()
        for name, contents in pair.items():
            (self.canonical / name).write_bytes(contents)
        (self.fixture / "revision").write_text("2")

    def set_bundle(self, pair):
        with tarfile.open(self.fixture / "bundle.tar", "w") as bundle:
            for name, contents in pair.items():
                entry = tarfile.TarInfo(name)
                entry.size = len(contents)
                bundle.addfile(entry, io.BytesIO(contents))

    def publish(self, mode="", username="omp-release-bot"):
        (self.fixture / "mode").write_text(mode)
        environment = {
            **os.environ,
            "PATH": f"{self.bin}{os.pathsep}{os.environ['PATH']}",
            "TMPDIR": str(self.scratch),
            "GITHUB_OUTPUT": str(self.output),
            "OBS_PRODUCTION_USER": username,
            "OBS_TESTED_RELEASE_PASSWORD": PASSWORD,
        }
        hashes = [hashlib.sha256(contents).hexdigest() for contents in self.tested.values()]
        return subprocess.run(
            ["bash", "-x", str(SCRIPT), TAG, SOURCE_SHA, *hashes],
            cwd=self.fixture,
            env=environment,
            capture_output=True,
            text=True,
            timeout=5,
        )

    def assert_rejected(self, result, reason):
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(reason, result.stderr)
        self.assertFalse(self.output.exists())
        self.assertNotIn(PASSWORD, result.stderr + result.stdout)
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_commits_once_and_reads_back_the_exact_pair(self):
        result = self.publish()

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.output.read_text(), f"revision=3\nsrcmd5={'3' * 32}\n")
        self.assertEqual({file.name: file.read_bytes() for file in self.canonical.iterdir()}, self.tested)
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)
        self.assertNotIn(PASSWORD, result.stderr + result.stdout)
        self.assertEqual(list(self.scratch.iterdir()), [])

    def test_same_version_with_identical_bytes_is_a_no_op(self):
        self.set_canonical(self.tested)
        result = self.publish()

        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.output.read_text(), f"revision=2\nsrcmd5={'2' * 32}\n")
        self.assertNotIn("commit", (self.fixture / "osc-calls").read_text().splitlines())

    def test_same_version_with_changed_bytes_cannot_be_replaced(self):
        changed = dict(self.tested)
        changed[f"{PACKAGE}_3.3.0.tar.xz"] = b"older bytes for this version"
        self.set_canonical(changed)
        result = self.publish()

        self.assert_rejected(result, "Refusing to replace version")
        self.assertEqual({file.name: file.read_bytes() for file in self.canonical.iterdir()}, changed)
        self.assertNotIn("commit", (self.fixture / "osc-calls").read_text().splitlines())

    def test_a_previous_newer_revision_blocks_submission_even_after_rollback(self):
        result = self.publish("historical-newer")

        self.assert_rejected(result, "canonical OBS has already reached 3.4.0")
        self.assertEqual((self.fixture / "revision").read_text(), "2")

    def test_a_historical_version_cannot_be_reintroduced_after_rollback(self):
        result = self.publish("historical-equal")

        self.assert_rejected(result, "Refusing to republish historical version")
        self.assertEqual((self.fixture / "revision").read_text(), "2")

    def test_either_release_asset_hash_mismatch_prevents_any_obs_command(self):
        for member in self.tested:
            with self.subTest(member=member):
                changed = dict(self.tested)
                changed[member] += b"changes after the source was tested"
                self.set_bundle(changed)
                result = self.publish()

                self.assert_rejected(result, "does not match both tested source digests")
                self.assertFalse((self.fixture / "osc-calls").exists())

    def test_tag_moved_after_the_release_upload_prevents_any_obs_command(self):
        result = self.publish("moved-tag")

        self.assert_rejected(result, "current release tag does not match the tested commit")
        self.assertFalse((self.fixture / "osc-calls").exists())

    def test_outdated_checkout_is_not_retried_or_reported_as_success(self):
        result = self.publish("outdated")

        self.assert_rejected(result, "checkout may be outdated")
        self.assertEqual((self.fixture / "revision").read_text(), "2")
        self.assertEqual((self.fixture / "osc-calls").read_text().splitlines().count("commit"), 1)

    def test_intervening_revision_is_not_certified_for_publication(self):
        result = self.publish("intervening")

        self.assert_rejected(result, "A concurrent OBS revision intervened")

    def test_changed_readback_is_not_certified_for_publication(self):
        result = self.publish("bad-readback")

        self.assert_rejected(result, "Committed OBS source bytes do not match the tested source pair")

    def test_personal_maintainer_credentials_are_rejected(self):
        result = self.publish(username="KlondikeMarlen")

        self.assert_rejected(result, "dedicated package bot")
        self.assertFalse((self.fixture / "osc-calls").exists())


if __name__ == "__main__":
    unittest.main()
