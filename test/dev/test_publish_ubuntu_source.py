import hashlib
import json
import os
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path


SCRIPT = Path(__file__).resolve().parents[2] / ".github/scripts/publish-ubuntu-source.sh"
TAG = "v3.3.0"
PACKAGE = "omp-instance-control"
WORKFLOW = "Test and Prepare Ubuntu Release Sources"

# The local origin and producer artifacts are real files; only GitHub's CLI is substituted.
GH = """#!/usr/bin/env python3
import shutil
import sys
from pathlib import Path

fixture = Path(sys.argv[0]).parent.parent
args = sys.argv[1:]
release = fixture / "ubuntu-source.tar"
if args[:2] == ["run", "download"]:
    assert args[2:4] == ["42", "-n"] and args[5:] == ["--dir", "inputs"], args
    shutil.copytree(fixture / args[4], args[6])
elif args[:2] == ["release", "create"]:
    assert args[2] == "v3.3.0" and not release.exists(), args
    shutil.copyfile(args[3], release)
elif args[:2] == ["release", "download"]:
    destination = Path(args[-1])
    destination.mkdir()
    shutil.copyfile(release, destination / release.name)
elif args[0] == "api":
    print("v3.3.0" if release.exists() else "v3.2.1")
else:
    raise AssertionError(args)
"""


class ReleaseAssetPublicationTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.origin = self.root / "origin"
        self.checkout = self.root / "checkout"
        self.origin.mkdir()
        self.git(self.origin, "init", "--quiet", "--initial-branch=main")
        self.git(self.origin, "config", "user.name", "Release Test")
        self.git(self.origin, "config", "user.email", "release-test@example.invalid")
        debian = self.origin / "debian"
        debian.mkdir()
        (debian / "changelog").write_text(
            f"{PACKAGE} (3.3.0) unstable; urgency=medium\n\n  * Release.\n\n"
            " -- Release Test <release-test@example.invalid>  Mon, 30 Nov 2026 00:00:00 +0000\n"
        )
        self.git(self.origin, "add", "debian/changelog")
        self.git(self.origin, "commit", "--quiet", "-m", "Release")
        self.source_sha = self.git(self.origin, "rev-parse", "HEAD")
        self.git(self.origin, "tag", "-a", TAG, "-m", "Release")
        self.git(self.root, "clone", "--quiet", str(self.origin), str(self.checkout))

        self.asset = self.root / "ubuntu-source.tar"
        self.event = self.root / "event.json"
        self.output = self.root / "outputs"
        self.bin = self.root / "bin"
        self.bin.mkdir()
        github = self.bin / "gh"
        github.write_text(GH)
        github.chmod(0o700)

    def git(self, cwd, *args):
        return subprocess.check_output(["git", *args], cwd=cwd, text=True).strip()

    def add_artifact(self, name, content, *, source_line=None):
        artifact = self.root / name
        artifact.mkdir()
        pair = {
            f"{PACKAGE}_3.3.0.dsc": b"descriptor",
            f"{PACKAGE}_3.3.0.tar.xz": content,
        }
        if source_line is None:
            source_line = f"# tested-source-sha: {self.source_sha}\n"
        manifest = source_line
        for filename, contents in pair.items():
            (artifact / filename).write_bytes(contents)
            manifest += f"{hashlib.sha256(contents).hexdigest()}  {filename}\n"
        (artifact / "SHA256SUMS").write_text(manifest)
        return pair

    def publish(self, **event_overrides):
        run = {
            "id": 42,
            "path": ".github/workflows/prepare-obs-source.yml",
            "name": WORKFLOW,
            "event": "push",
            "conclusion": "success",
            "head_branch": TAG,
            "head_sha": self.source_sha,
            "run_attempt": 2,
            **event_overrides,
        }
        self.event.write_text(json.dumps({"workflow_run": run}))
        return subprocess.run(
            ["bash", str(SCRIPT)],
            cwd=self.checkout,
            env={
                **os.environ,
                "PATH": f"{self.bin}{os.pathsep}{os.environ['PATH']}",
                "GH_REPO": "test/isolated",
                "GITHUB_EVENT_PATH": str(self.event),
                "GITHUB_OUTPUT": str(self.output),
            },
            capture_output=True,
            text=True,
            timeout=5,
        )

    def assert_rejected_without_release(self, result, reason):
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(reason, result.stderr)
        self.assertFalse(self.asset.exists())
        self.assertFalse(self.output.exists())

    def test_publishes_the_exact_attempt_and_accepts_an_identical_retry(self):
        self.add_artifact(f"tested-ubuntu-source-{TAG}-1", b"different attempt")
        pair = self.add_artifact(f"tested-ubuntu-source-{TAG}-2", b"tested attempt")

        result = self.publish()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(f"source_sha={self.source_sha}\n", self.output.read_text())
        with tarfile.open(self.asset) as bundle:
            self.assertEqual(bundle.getnames(), list(pair))
            for name, contents in pair.items():
                self.assertEqual(bundle.extractfile(name).read(), contents)

        published = self.asset.read_bytes()
        retry = self.publish()
        self.assertEqual(retry.returncode, 0, retry.stderr)
        self.assertEqual(self.asset.read_bytes(), published)

    def test_legacy_producer_completion_cannot_publish(self):
        result = self.publish(name="Prepare Ubuntu Release Sources")

        self.assert_rejected_without_release(result, "Expected a successful tag-push run of the release test workflow")

    def test_release_tag_moved_on_origin_rejects_a_stale_tested_commit(self):
        self.git(self.origin, "commit", "--quiet", "--allow-empty", "-m", "Move target")
        self.git(self.origin, "tag", "--force", TAG)
        self.add_artifact(f"tested-ubuntu-source-{TAG}-2", b"tested before the tag move")

        result = self.publish()

        self.assert_rejected_without_release(result, "current release tag does not match the tested commit")

    def test_artifact_for_another_commit_cannot_publish(self):
        self.add_artifact(
            f"tested-ubuntu-source-{TAG}-2",
            b"different commit",
            source_line=f"# tested-source-sha: {'0' * 40}\n",
        )

        result = self.publish()

        self.assert_rejected_without_release(result, "source artifact does not match the tested commit")


if __name__ == "__main__":
    unittest.main()
