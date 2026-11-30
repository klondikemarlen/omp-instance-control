import argparse
import hashlib
import re
import shutil
import subprocess
import tempfile
import xml.etree.ElementTree as ET
from pathlib import Path
from urllib.parse import quote
from urllib.request import urlopen


PACKAGE = "omp-instance-control"
CANONICAL_OBS = (
    "https://api.opensuse.org/public/source/"
    f"home:klondikemarlen:{PACKAGE}/{PACKAGE}"
)


def canonical_revisions():
    with urlopen(f"{CANONICAL_OBS}/_history", timeout=20) as response:
        history = ET.parse(response).getroot()

    revisions = history.findall("revision")
    if history.tag != "revisionlist" or not revisions:
        raise SystemExit("Canonical OBS source history is unavailable; refusing to prepare sources.")

    return revisions


def require_new_version(version):
    for revision in canonical_revisions():
        published_version = revision.findtext("version")
        if not published_version:
            raise SystemExit("A canonical OBS revision has no version; refusing to build.")

        comparison = subprocess.run(["dpkg", "--compare-versions", version, "gt", published_version])
        if comparison.returncode == 1:
            raise SystemExit(
                f"Version {version} does not advance canonical OBS ({published_version}). "
                "Use the pinned bootstrap inputs for an existing release, or bump debian/changelog."
            )
        comparison.check_returncode()


def get_canonical_pair(version, source_sha, srcmd5, expected_hashes, files):
    if not re.fullmatch(r"[0-9a-f]{32}", srcmd5) or not all(
        re.fullmatch(r"[0-9a-f]{64}", digest) for digest in expected_hashes
    ):
        raise SystemExit("Bootstrap requires an OBS srcmd5 and both reviewed lowercase SHA-256 hashes.")

    for revision in canonical_revisions():
        if (
            revision.findtext("srcmd5") == srcmd5
            and revision.findtext("version") == version
            and revision.findtext("comment") == f"Release {version} from {source_sha}"
        ):
            break
    else:
        raise SystemExit("The pinned canonical OBS revision does not identify this release and Git commit.")

    for file, expected in zip(files, expected_hashes):
        url = f"{CANONICAL_OBS}/{quote(file.name)}?rev={srcmd5}"
        with urlopen(url, timeout=20) as response, file.open("xb") as destination:
            shutil.copyfileobj(response, destination)
        if sha256(file) != expected:
            raise SystemExit(f"Canonical OBS bytes do not match the reviewed SHA-256 for {file.name}.")

    return expected_hashes


def sha256(file):
    with file.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def prepare_sources(checkout, artifact, tag, srcmd5, dsc_sha256, tar_sha256):
    source_sha = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=checkout, text=True).strip()
    changelog = subprocess.check_output(["dpkg-parsechangelog"], cwd=checkout, text=True)
    fields = dict(
        line.split(": ", 1) for line in changelog.splitlines() if line.startswith(("Source: ", "Version: "))
    )
    if fields.get("Source") != PACKAGE or "Version" not in fields:
        raise SystemExit(f"Expected a Debian changelog for {PACKAGE}.")

    version = fields["Version"]
    if tag != f"v{version}":
        raise SystemExit(f"Release tag {tag} does not match Debian changelog version {version}.")

    files = [artifact / f"{PACKAGE}_{version}{suffix}" for suffix in (".dsc", ".tar.xz")]
    artifact.mkdir()
    if srcmd5 or dsc_sha256 or tar_sha256:
        hashes = get_canonical_pair(version, source_sha, srcmd5, (dsc_sha256, tar_sha256), files)
    else:
        require_new_version(version)
        subprocess.run(["./bin/package", "source"], cwd=checkout, check=True)
        # Refuse to offer rebuilt bytes if the version reached OBS during the build.
        require_new_version(version)
        for file in files:
            shutil.move(checkout / "build" / "debian" / file.name, file)
        hashes = tuple(sha256(file) for file in files)

    with tempfile.TemporaryDirectory() as scratch:
        subprocess.run(["dpkg-source", "-x", files[0], Path(scratch) / "source"], check=True)

    with (artifact / "SHA256SUMS").open("x") as manifest:
        manifest.write(f"# source-sha: {source_sha}\n")
        for file, digest in zip(files, hashes):
            manifest.write(f"{digest}  {file.name}\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Prepare the immutable Debian source inputs for OBS.")
    parser.add_argument("checkout", type=Path, help="Detached checkout of the reviewed Git commit")
    parser.add_argument("artifact", type=Path, help="New directory for the source pair and SHA256SUMS")
    parser.add_argument("tag", help="Verified vX.Y.Z release tag")
    parser.add_argument("obs_srcmd5", nargs="?", default="")
    parser.add_argument("dsc_sha256", nargs="?", default="")
    parser.add_argument("tar_sha256", nargs="?", default="")
    args = parser.parse_args()
    prepare_sources(args.checkout, args.artifact, args.tag, args.obs_srcmd5, args.dsc_sha256, args.tar_sha256)
