import argparse
import hashlib
import os
import shutil
import subprocess
import tempfile
from pathlib import Path


PACKAGE = "omp-instance-control"
JMESPATH_MODULE = "github.com/jmespath/go-jmespath"
DEBIAN_GO_SOURCE = Path("/usr/share/gocode/src")


def sha256(file):
    with file.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def check_out_source(repository, source_sha, checkout):
    checkout.mkdir()
    subprocess.run(["git", "init", "--quiet"], cwd=checkout, check=True)
    subprocess.run(
        ["git", "fetch", "--quiet", "--no-tags", "--depth=1", repository, source_sha],
        cwd=checkout,
        check=True,
    )
    subprocess.run(["git", "checkout", "--quiet", "--detach", source_sha], cwd=checkout, check=True)


def test_source(workspace):
    # Match debian/rules without modifying the selected commit's tracked go.mod.
    modfile = workspace / "release-test.mod"
    replacement = f"{JMESPATH_MODULE}@v0.4.0={DEBIAN_GO_SOURCE / JMESPATH_MODULE}"
    with modfile.open("x") as module:
        subprocess.run(["go", "mod", "edit", f"-replace={replacement}", "-print", "go.mod"], stdout=module, check=True)

    test_environment = os.environ.copy()
    test_environment["GOFLAGS"] = f"-mod=readonly -modfile={modfile}"
    subprocess.run(["make", "--always-make", "test"], env=test_environment, check=True)


def prepare_sources(source_sha, artifact):
    actual_sha = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    if actual_sha != source_sha:
        raise SystemExit(f"Expected source {source_sha}, got {actual_sha}.")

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
        file.chmod(0o644)

    with tempfile.TemporaryDirectory() as scratch:
        subprocess.run(["dpkg-source", "-x", dsc, Path(scratch) / "source"], check=True)

    with (artifact / "SHA256SUMS").open("x") as manifest:
        manifest.write(f"# tested-source-sha: {source_sha}\n")
        for file in (dsc, tarball):
            manifest.write(f"{sha256(file)}  {file.name}\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Prepare the immutable Debian source inputs for OBS.")
    parser.add_argument("artifact", type=Path, help="New directory for the source pair and SHA256SUMS")
    parser.add_argument("repository", type=Path, help="Read-only source repository")
    parser.add_argument("source_sha", help="Approved full commit SHA")
    args = parser.parse_args()

    with tempfile.TemporaryDirectory(prefix="publish-source-") as scratch:
        workspace = Path(scratch)
        home = workspace / "home"
        home.mkdir()
        os.environ["HOME"] = str(home)
        os.umask(0o022)

        checkout = workspace / "checkout"
        check_out_source(args.repository, args.source_sha, checkout)
        os.chdir(checkout)
        test_source(workspace)
        prepare_sources(args.source_sha, args.artifact)
