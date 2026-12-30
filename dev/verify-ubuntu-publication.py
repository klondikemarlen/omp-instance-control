#!/usr/bin/env python3

import argparse
import datetime
import hashlib
import re
import signal
import subprocess
import sys
import time
import xml.etree.ElementTree as ET
from email.utils import parsedate_to_datetime
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.request import HTTPRedirectHandler, Request, build_opener


PACKAGE = "omp-instance-control"
PROJECT = f"home:klondikemarlen:{PACKAGE}"
REPOSITORY = "xUbuntu_26.04"
OBS_ARCH = "x86_64"
APT_ARCH = "amd64"
API = "https://api.opensuse.org/public"
SOURCE = f"{API}/source/{PROJECT}/{PACKAGE}"
BUILD = f"{API}/build/{PROJECT}/{REPOSITORY}/{OBS_ARCH}/{PACKAGE}"
RESULT = f"{API}/build/{PROJECT}/_result?package={PACKAGE}&repository={REPOSITORY}&arch={OBS_ARCH}"
ARCHIVE = f"https://download.opensuse.org/repositories/home:/klondikemarlen:/{PACKAGE}/{REPOSITORY}/"
SOURCE_FILE = Path(__file__).resolve().parents[1] / f"{PACKAGE}.sources"
SHA256 = re.compile(r"[0-9a-f]{64}")
SRCMD5 = re.compile(r"[0-9a-f]{32}")
WAIT_SECONDS = 12 * 60
POLL_SECONDS = 10
# The first supported upgrade baseline verified in the production signed archive.
OLDEST_UPGRADE_BASELINE = (5, 4, 5)


class Pending(Exception):
    """The submitted release is not visible across OBS and APT yet."""


class DeadlineExceeded(Exception):
    """The total verification time, including in-flight reads, has elapsed."""


class HTTPSRedirects(HTTPRedirectHandler):
    def redirect_request(self, request, fp, code, msg, headers, newurl):
        if not newurl.startswith("https://"):
            raise SystemExit(f"Refusing non-HTTPS redirect from {request.full_url}.")
        return super().redirect_request(request, fp, code, msg, headers, newurl)


HTTP = build_opener(HTTPSRedirects())


def open_public(url):
    request = Request(url, headers={"Cache-Control": "no-cache"})
    return HTTP.open(request, timeout=15)


def read_public(url):
    with open_public(url) as response:
        return response.read()


def public_sha256(url):
    with open_public(url) as response:
        return hashlib.file_digest(response, "sha256").hexdigest()


def read_xml(url, tag):
    data = read_public(url)
    root = ET.fromstring(data)
    if root.tag != tag:
        raise SystemExit(f"Unexpected OBS response for {url}: expected <{tag}>.")
    return root


def current_source():
    directory = read_xml(SOURCE, "directory")
    revision = directory.get("rev", "")
    source_id = directory.get("srcmd5", "")
    if directory.get("name") != PACKAGE or not re.fullmatch(r"[1-9][0-9]*", revision) or not SRCMD5.fullmatch(source_id):
        raise Pending("OBS does not identify a committed production source revision yet.")
    return revision, source_id


def verify_submitted_source(source_id, expected):
    pin = f"rev={source_id}"
    directory = read_xml(f"{SOURCE}?{pin}", "directory")
    if directory.get("name") != PACKAGE or directory.get("srcmd5") != source_id:
        raise SystemExit(f"OBS did not return pinned production source tree {source_id}.")

    entries = {entry.get("name") for entry in directory.findall("entry")}
    missing = expected.keys() - entries
    if missing:
        raise Pending(f"Production source tree {source_id} lacks {', '.join(sorted(missing))}.")
    if entries != expected.keys():
        raise SystemExit(f"Production source tree {source_id} contains more than the submitted source pair.")

    # OBS regenerates the Debian source outputs when building; those are not the submitted files.
    for filename, expected_sha256 in expected.items():
        if public_sha256(f"{SOURCE}/{filename}?{pin}") != expected_sha256:
            raise SystemExit(f"Submitted SHA-256 mismatch for {filename} in OBS source tree {source_id}.")


def successful_build(revision, source_id, version):
    result = read_xml(RESULT, "resultlist")
    target = result.find(f"result[@project='{PROJECT}'][@repository='{REPOSITORY}'][@arch='{OBS_ARCH}']")
    status = target.find(f"status[@package='{PACKAGE}']") if target is not None else None
    if status is None or status.get("code") != "succeeded" or target.get("dirty") == "true":
        code = status.get("code") if status is not None else "missing"
        raise Pending(f"Production build result is {code!r} or still dirty.")

    # Unlike _buildinfo, _buildenv is an output of the completed build, not the next build's inputs.
    build_env = read_xml(f"{BUILD}/_buildenv", "buildinfo")
    if (
        build_env.get("project") != PROJECT
        or build_env.get("repository") != REPOSITORY
        or build_env.get("package") != PACKAGE
        or build_env.findtext("arch") != OBS_ARCH
    ):
        raise SystemExit("OBS build output did not identify the expected production build target.")

    history = read_xml(f"{BUILD}/_history", "buildhistory").findall("entry")
    latest = history[-1] if history else None
    versrel = build_env.findtext("versrel", "")
    build_count = build_env.findtext("bcnt", "")
    if (
        build_env.findtext("srcmd5") != source_id
        or not versrel.startswith(f"{version}-")
        or not re.fullmatch(r"[1-9][0-9]*", build_count)
        or latest is None
        or latest.get("srcmd5") != source_id
        or latest.get("rev") != revision
        or latest.get("versrel") != versrel
        or latest.get("bcnt") != build_count
    ):
        raise Pending(f"The completed production build does not yet identify {version} from {source_id}.")
    return versrel, build_count, latest.get("time")


def deb822(data):
    fields = {}
    field = None
    for line in data.decode("utf-8").splitlines():
        if not line:
            if fields:
                yield fields
                fields = {}
                field = None
            continue
        if field is not None and line.startswith((" ", "\t")):
            fields[field] += "\n" + line[1:]
            continue
        name, colon, value = line.partition(":")
        field = name.lower()
        if not colon or not re.fullmatch(r"[a-z0-9-]+", field) or field in fields:
            raise SystemExit(f"Invalid or duplicate Debian field: {name!r}.")
        fields[field] = value.strip()
    if fields:
        yield fields


def single_paragraph(data, name):
    paragraphs = list(deb822(data))
    if len(paragraphs) != 1:
        raise SystemExit(f"Expected one Debian control paragraph in {name}.")
    return paragraphs[0]


def prepare_keyring(keyring):
    subprocess.run(["gpgv", "--version"], stdout=subprocess.DEVNULL, check=True, timeout=15)
    source = single_paragraph(SOURCE_FILE.read_bytes(), SOURCE_FILE.name)
    if source.get("uris") != ARCHIVE:
        raise SystemExit(f"{SOURCE_FILE.name} does not identify the canonical Ubuntu archive.")

    key_lines = source.get("signed-by", "").strip().splitlines()
    if (
        not key_lines
        or key_lines[0] != "-----BEGIN PGP PUBLIC KEY BLOCK-----"
        or key_lines[-1] != "-----END PGP PUBLIC KEY BLOCK-----"
    ):
        raise SystemExit(f"{SOURCE_FILE.name} has no embedded archive key.")
    key = "\n".join("" if line == "." else line for line in key_lines) + "\n"
    # Export parsed public keys, not just decoded ASCII armor.
    with keyring.open("xb") as output:
        subprocess.run(
            ["gpg", "--batch", "--no-options", "--no-autostart", "--homedir", str(keyring.parent),
             "--import-options", "import-export", "--import"],
            input=key.encode(),
            stdout=output,
            check=True,
            timeout=15,
        )
        if output.tell() == 0:
            raise SystemExit(f"{SOURCE_FILE.name} contains no usable public archive key.")


def release_date(value):
    date = parsedate_to_datetime(value)
    # OBS spells the zone "UTC", which Python's RFC 2822 parser treats as unspecified.
    if date.tzinfo is None:
        date = date.replace(tzinfo=datetime.timezone.utc)
    return date


def signed_release(keyring):
    in_release = read_public(f"{ARCHIVE}InRelease")
    verified = subprocess.run(
        [
            "gpgv", "--homedir", str(keyring.parent), "--keyring", str(keyring),
            "--weak-digest", "SHA1", "--output", "-", "-",
        ],
        input=in_release,
        capture_output=True,
        timeout=15,
    )
    if verified.returncode != 0:
        raise SystemExit(f"APT InRelease did not verify with the checkout's archive key:\n{verified.stderr.decode().strip()}")

    release = single_paragraph(verified.stdout, "signed InRelease")
    if (
        release.get("origin") != f"obs://build.opensuse.org/{PROJECT}/{REPOSITORY}"
        or release.get("codename") != REPOSITORY
        or APT_ARCH not in release.get("architectures", "").split()
    ):
        raise SystemExit("Signed InRelease does not identify the expected Ubuntu archive.")

    now = datetime.datetime.now(datetime.timezone.utc)
    if release_date(release.get("date", "")) > now + datetime.timedelta(seconds=10):
        raise SystemExit("Signed InRelease is dated in the future.")
    if "valid-until" in release and release_date(release["valid-until"]) < now:
        raise SystemExit("Signed InRelease has expired.")
    return release


def index_checksum(release, filename):
    matches = []
    for line in release.get("sha256", "").splitlines():
        if not line.strip():
            continue
        fields = line.split()
        if len(fields) != 3:
            raise SystemExit("Invalid SHA256 entry in signed InRelease.")
        digest, size, path = fields
        if path == filename:
            matches.append((digest, size))

    if len(matches) != 1:
        raise SystemExit(f"Signed InRelease must list exactly one SHA256 entry for {filename}.")
    digest, size = matches[0]
    if not SHA256.fullmatch(digest) or not re.fullmatch(r"[0-9]+", size):
        raise SystemExit(f"Invalid signed SHA256 or size for {filename}.")
    return digest, int(size)


def signed_packages(keyring):
    release = signed_release(keyring)
    digest, size = index_checksum(release, "Packages")
    packages = read_public(f"{ARCHIVE}Packages")
    if len(packages) != size or hashlib.sha256(packages).hexdigest() != digest:
        raise Pending("Packages does not yet match the signed InRelease checksum (mirror/index update).")

    return [
        package
        for package in deb822(packages)
        if package.get("package") == PACKAGE and package.get("architecture") == APT_ARCH
    ]


def signed_binary_record(matches, version):
    path = f"{APT_ARCH}/{PACKAGE}_{version}_{APT_ARCH}.deb"
    if len(matches) != 1 or matches[0].get("filename") != path:
        raise SystemExit(f"Expected one signed package record for {path}.")
    digest = matches[0].get("sha256", "")
    if not SHA256.fullmatch(digest):
        raise SystemExit(f"Invalid signed binary SHA-256 for {path}.")
    return path, digest


def signed_binary(keyring, version):
    matches = [package for package in signed_packages(keyring) if package.get("version") == version]
    if not matches:
        raise Pending(f"Signed Packages does not yet list {PACKAGE} {version} ({APT_ARCH}).")
    return signed_binary_record(matches, version)


def stable_version(value):
    if re.fullmatch(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", value):
        return tuple(map(int, value.split(".")))
    return None


def fetch_binary(keyring, destination, before):
    versions = {}
    for package in signed_packages(keyring):
        version = package.get("version", "")
        order = stable_version(version)
        if order is None:
            continue
        if before is not None and not (OLDEST_UPGRADE_BASELINE <= order < before):
            continue
        versions.setdefault(order, []).append(package)

    if not versions:
        if before is None:
            raise SystemExit("Signed Packages lists no stable ompi release for scheduled QA.")
        candidate = ".".join(map(str, before))
        if before > OLDEST_UPGRADE_BASELINE:
            raise SystemExit(f"Upgrade QA requires a signed supported release older than ompi {candidate}.")
        print(f"Upgrade QA not run: ompi {candidate} has no supported predecessor.", flush=True)
        return

    matches = versions[max(versions)]
    version = matches[0]["version"]
    path, expected = signed_binary_record(matches, version)
    with open_public(f"{ARCHIVE}{path}") as response, destination.open("xb") as output:
        digest = hashlib.sha256()
        while chunk := response.read(1024 * 1024):
            output.write(chunk)
            digest.update(chunk)

    if digest.hexdigest() != expected:
        raise SystemExit(f"Archive download does not match the signed Packages digest for {path}.")
    print(f"Verified signed ompi {version} ({APT_ARCH}): {expected}", flush=True)


def expire(_signal, _frame):
    raise DeadlineExceeded


def verify(version, expected, keyring, revision, source_id):
    deb_name = f"{PACKAGE}_{version}_{APT_ARCH}.deb"
    checked_source = None
    last_reason = None
    signal.signal(signal.SIGALRM, expire)
    signal.alarm(WAIT_SECONDS)
    try:
        while True:
            try:
                if current_source() != (revision, source_id):
                    raise Pending(f"Production does not currently expose submitted OBS revision {revision} ({source_id}).")
                if source_id != checked_source:
                    verify_submitted_source(source_id, expected)
                    checked_source = source_id

                build = successful_build(revision, source_id, version)
                archive_path, signed_sha256 = signed_binary(keyring, version)
                if public_sha256(f"{BUILD}/{deb_name}") != signed_sha256:
                    raise Pending(f"Signed package digest does not match the successful OBS build's {deb_name}.")
                if public_sha256(f"{ARCHIVE}{archive_path}") != signed_sha256:
                    raise Pending(f"Archive download does not match the signed Packages digest for {deb_name}.")

                # OBS's binary endpoint is mutable; bracket its read with the completed-build identity.
                if successful_build(revision, source_id, version) != build or current_source() != (revision, source_id):
                    raise Pending("The production source or successful build changed during verification.")
            except Pending as error:
                reason = str(error)
            except HTTPError as error:
                error.close()
                if error.code not in (404, 429) and not 500 <= error.code < 600:
                    raise
                reason = f"HTTP {error.code} for {error.url}"
            except (URLError, TimeoutError) as error:
                reason = f"Public request did not complete: {error}"
            else:
                print(f"Verified submitted source SHA-256 hashes at production OBS revision {revision} ({source_id}).")
                print(f"Verified signed Ubuntu {REPOSITORY}/{APT_ARCH} package {PACKAGE} {version}: {signed_sha256}")
                print(f"The APT download matches production OBS build {build[0]} (build count {build[1]}).")
                return

            if reason != last_reason:
                print(f"Waiting: {reason}", file=sys.stderr, flush=True)
                last_reason = reason
            time.sleep(POLL_SECONDS)
    except DeadlineExceeded:
        reason = last_reason or "no complete OBS and APT evidence"
        raise SystemExit(f"Timed out after {WAIT_SECONDS}s verifying production Ubuntu release {version}: {reason}.") from None
    finally:
        signal.alarm(0)


def main():
    parser = argparse.ArgumentParser(description="Verify the exact signed Ubuntu package published by production OBS.")
    commands = parser.add_subparsers(dest="command", required=True)
    prepare = commands.add_parser("prepare-keyring", help="Check local tools and load the archive key before publishing")
    prepare.add_argument("keyring", type=Path)
    fetch = commands.add_parser("fetch-binary", help="Download a binary verified against the signed archive index")
    fetch.add_argument("keyring", type=Path)
    fetch.add_argument("destination", type=Path)
    fetch.add_argument("--before", help="Select the newest available supported release strictly older than this version")
    publication = commands.add_parser("verify", help="Check the published package against the prepared archive key")
    publication.add_argument("keyring", type=Path)
    publication.add_argument("version")
    publication.add_argument("dsc_sha256", metavar="DSC_SHA256")
    publication.add_argument("tar_sha256", metavar="TAR_SHA256")
    publication.add_argument("revision")
    publication.add_argument("srcmd5")
    args = parser.parse_args()
    if args.command == "prepare-keyring":
        prepare_keyring(args.keyring)
        return

    if args.command == "fetch-binary":
        before = None if args.before is None else stable_version(args.before)
        if args.before is not None and before is None:
            parser.error("expected a stable X.Y.Z Debian version for --before")
        fetch_binary(args.keyring, args.destination, before)
        return

    if not re.fullmatch(r"[1-9][0-9]*", args.revision) or not SRCMD5.fullmatch(args.srcmd5):
        parser.error("expected the submitted OBS revision and srcmd5")
    if stable_version(args.version) is None:
        parser.error("expected a stable X.Y.Z Debian version")
    if not all(SHA256.fullmatch(digest) for digest in (args.dsc_sha256, args.tar_sha256)):
        parser.error("both SHA-256 hashes must be 64 lowercase hexadecimal digits")

    expected = {
        f"{PACKAGE}_{args.version}.dsc": args.dsc_sha256,
        f"{PACKAGE}_{args.version}.tar.xz": args.tar_sha256,
    }
    verify(args.version, expected, args.keyring, args.revision, args.srcmd5)


if __name__ == "__main__":
    try:
        main()
    except (ET.ParseError, OSError, Pending, subprocess.SubprocessError, ValueError) as error:
        raise SystemExit(f"Could not verify production Ubuntu publication: {error}") from None
