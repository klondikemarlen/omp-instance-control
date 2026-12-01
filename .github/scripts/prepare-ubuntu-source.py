import argparse
import hashlib
import shutil
import subprocess
import tempfile
from pathlib import Path


PACKAGE = "omp-instance-control"


def sha256(file):
    with file.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def prepare_sources(artifact):
    source_sha = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    changelog = subprocess.check_output(["dpkg-parsechangelog"], text=True)
    fields = dict(
        line.split(": ", 1) for line in changelog.splitlines() if line.startswith(("Source: ", "Version: "))
    )
    if fields.get("Source") != PACKAGE or "Version" not in fields:
        raise SystemExit(f"Expected a Debian changelog for {PACKAGE}.")

    version = fields["Version"]

    dsc = artifact / f"{PACKAGE}_{version}.dsc"
    tarball = artifact / f"{PACKAGE}_{version}.tar.xz"
    artifact.mkdir()
    subprocess.run(["./bin/package", "source"], check=True)
    for file in (dsc, tarball):
        shutil.move(Path("build/debian") / file.name, file)

    with tempfile.TemporaryDirectory() as scratch:
        subprocess.run(["dpkg-source", "-x", dsc, Path(scratch) / "source"], check=True)

    with (artifact / "SHA256SUMS").open("x") as manifest:
        manifest.write(f"# tested-source-sha: {source_sha}\n")
        for file in (dsc, tarball):
            manifest.write(f"{sha256(file)}  {file.name}\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Prepare the immutable Debian source inputs for OBS.")
    parser.add_argument("artifact", type=Path, help="New directory for the source pair and SHA256SUMS")
    args = parser.parse_args()
    prepare_sources(args.artifact)
