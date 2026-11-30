#!/usr/bin/env python3

import argparse
import hashlib
import re
import sys
import time
import xml.etree.ElementTree as ET
from urllib.error import HTTPError, URLError
from urllib.parse import quote
from urllib.request import urlopen


API = "https://api.opensuse.org/public"
PACKAGE = "omp-instance-control"
PROJECT = f"home:klondikemarlen:{PACKAGE}:source-staging"
REPOSITORY = "xUbuntu_26.04"
ARCH = "x86_64"
SOURCE = f"source/{PROJECT}/{PACKAGE}"
BUILD = f"build/{PROJECT}/{REPOSITORY}/{ARCH}/{PACKAGE}"
RESULT = f"build/{PROJECT}/_result?package={PACKAGE}&repository={REPOSITORY}&arch={ARCH}"
WAIT_SECONDS = 12 * 60
POLL_SECONDS = 10


class Pending(Exception):
    """The exact source and successful build are not yet established."""


class PublicOBS:
    def __init__(self, deadline):
        self.deadline = deadline

    def open(self, path):
        remaining = self.deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("verification deadline reached")
        return urlopen(f"{API}/{path}", timeout=min(15, remaining))

    def xml(self, path, tag):
        with self.open(path) as response:
            root = ET.parse(response).getroot()
        if root.tag != tag:
            raise SystemExit(f"Unexpected OBS response for {path}: expected <{tag}>.")
        return root


def require_unpublished(obs):
    for path, tag, identity in (
        (f"source/{PROJECT}/_meta", "project", {"name": PROJECT}),
        (f"{SOURCE}/_meta", "package", {"name": PACKAGE, "project": PROJECT}),
    ):
        metadata = obs.xml(path, tag)
        flags = metadata.findall("publish/*")
        if (
            any(metadata.get(key) != value for key, value in identity.items())
            or len(flags) != 1
            or flags[0].tag != "disable"
            or flags[0].attrib
        ):
            raise SystemExit(f"{tag.title()} metadata must explicitly disable publishing without exceptions.")


def current_source(obs):
    directory = obs.xml(SOURCE, "directory")
    revision = directory.get("rev", "")
    if directory.get("name") != PACKAGE or not re.fullmatch(r"[1-9][0-9]*", revision):
        raise Pending("No committed OBS source revision is visible yet.")

    service = directory.find("serviceinfo")
    source_id = directory.get("srcmd5", "")
    if service is not None:
        code = service.get("code")
        if code == "failed":
            raise SystemExit(f"OBS reports a failed source service at revision {revision}.")
        if code != "succeeded":
            raise Pending(f"OBS source service has not succeeded at revision {revision}.")
        # New-style OBS services identify their completed tree separately from _service itself.
        source_id = service.get("xsrcmd5", source_id)

    if not re.fullmatch(r"[0-9a-f]{32}", source_id):
        raise Pending(f"OBS has no immutable source tree for revision {revision} yet.")
    return revision, source_id


def verify_files(obs, source_id, expected):
    pin = f"rev={source_id}"
    directory = obs.xml(f"{SOURCE}?{pin}", "directory")
    if directory.get("name") != PACKAGE or directory.get("srcmd5") != source_id:
        raise SystemExit(f"OBS did not return pinned source tree {source_id}.")

    entries = {entry.get("name") for entry in directory.findall("entry")}
    missing = expected.keys() - entries
    if missing:
        raise Pending(f"Source tree {source_id} lacks {', '.join(sorted(missing))}.")

    for filename, digest in expected.items():
        with obs.open(f"{SOURCE}/{quote(filename, safe='')}?{pin}") as response:
            actual = hashlib.file_digest(response, "sha256").hexdigest()
        if actual != digest:
            raise SystemExit(f"SHA-256 mismatch for {filename} in OBS source tree {source_id}.")


def successful_build(obs, source_id, version, dsc_name):
    info = obs.xml(f"{BUILD}/_buildinfo", "buildinfo")
    if (
        info.get("project") != PROJECT
        or info.get("repository") != REPOSITORY
        or info.get("package") != PACKAGE
        or info.findtext("arch") != ARCH
    ):
        raise SystemExit("OBS build information did not identify the expected staging target.")
    if info.findtext("srcmd5") != source_id:
        raise Pending(f"Build information does not yet refer to source tree {source_id}.")
    if info.findtext("specfile") not in (dsc_name, f"_service:extract_file:{dsc_name}"):
        raise SystemExit(f"OBS build information does not select {dsc_name}.")

    result = obs.xml(RESULT, "resultlist")
    target = result.find(f"result[@project='{PROJECT}'][@repository='{REPOSITORY}'][@arch='{ARCH}']")
    status = target.find(f"status[@package='{PACKAGE}']") if target is not None else None
    code = status.get("code", "unknown") if status is not None else "missing"
    if code != "succeeded" or target.get("dirty") == "true":
        raise Pending(f"Staging build result is {code!r} or still dirty for source tree {source_id}.")

    history = obs.xml(f"{BUILD}/_history", "buildhistory").findall("entry")
    latest = history[-1] if history else None
    if latest is None or latest.get("srcmd5") != source_id:
        raise Pending(f"Latest successful build history does not identify source tree {source_id}.")
    versrel = latest.get("versrel", "")
    if versrel != info.findtext("versrel") or not versrel.startswith(f"{version}-"):
        raise Pending(f"Build history does not yet confirm release {version} for source tree {source_id}.")
    return versrel


def verify(tag, dsc_hash, tar_hash):
    version = tag[1:]
    dsc_name = f"{PACKAGE}_{version}.dsc"
    expected = {
        f"_service:extract_file:{dsc_name}": dsc_hash,
        f"_service:extract_file:{PACKAGE}_{version}.tar.xz": tar_hash,
    }
    obs = PublicOBS(time.monotonic() + WAIT_SECONDS)
    require_unpublished(obs)

    last_reason = None
    checked_source = None
    while time.monotonic() < obs.deadline:
        try:
            revision, source_id = current_source(obs)
            if checked_source != source_id:
                verify_files(obs, source_id, expected)
                checked_source = source_id
            versrel = successful_build(obs, source_id, version, dsc_name)
            require_unpublished(obs)
            if current_source(obs) != (revision, source_id):
                raise Pending("The committed OBS revision changed during verification.")
        except Pending as error:
            reason = str(error)
        except HTTPError as error:
            if error.code not in (404, 429) and not 500 <= error.code < 600:
                raise
            reason = f"OBS is not ready: HTTP {error.code} for {error.url.removeprefix(API + '/')}"
        except (URLError, TimeoutError) as error:
            if last_reason is not None and time.monotonic() >= obs.deadline:
                break
            reason = f"OBS request did not complete: {error}"
        else:
            print(f"Verified {tag}: both reviewed SHA-256 hashes match OBS revision {revision} (srcmd5 {source_id}).")
            print(f"Successful {PROJECT}/{PACKAGE} build: {REPOSITORY}/{ARCH}, {versrel}; publishing disabled.")
            print("This verifies the staged inputs and build, not whether the last trigger ran a fresh import.")
            return

        if reason != last_reason:
            print(f"Waiting: {reason}", file=sys.stderr, flush=True)
            last_reason = reason
        remaining = obs.deadline - time.monotonic()
        if remaining > 0:
            time.sleep(min(POLL_SECONDS, remaining))

    raise SystemExit(f"Timed out waiting for verified staging of {tag}: {last_reason or 'no OBS evidence'}.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(prog="verify-ubuntu-staging", description="Verify an unpublished OBS staging build.")
    parser.add_argument("tag", metavar="TAG")
    parser.add_argument("dsc_sha256", metavar="DSC_SHA256")
    parser.add_argument("tar_sha256", metavar="TAR_SHA256")
    args = parser.parse_args()
    if not re.fullmatch(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", args.tag):
        parser.error("TAG must be a full vX.Y.Z release tag")
    if not all(re.fullmatch(r"[0-9a-f]{64}", digest) for digest in (args.dsc_sha256, args.tar_sha256)):
        parser.error("both SHA-256 hashes must be 64 lowercase hexadecimal digits")
    try:
        verify(args.tag, args.dsc_sha256, args.tar_sha256)
    except HTTPError as error:
        if error.code == 404:
            raise SystemExit(f"Public OBS staging metadata is unavailable: {error.url}.") from None
        raise SystemExit(f"OBS returned HTTP {error.code} for {error.url}.") from None
    except (ET.ParseError, URLError, TimeoutError) as error:
        raise SystemExit(f"Could not verify public OBS staging: {error}") from None
