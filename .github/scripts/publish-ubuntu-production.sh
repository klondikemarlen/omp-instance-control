#!/usr/bin/env bash
# Run after the tested source pair is attached to its GitHub Release, under the workflow's writer lock.
set +x
set -euo pipefail
umask 077

fail() { printf '%s\n' "$*" >&2; exit 1; }

(( $# == 4 )) || fail 'Usage: publish-ubuntu-production.sh TAG SOURCE_SHA DSC_SHA256 TAR_SHA256'
tag=$1
source_sha=$2
dsc_hash=$3
tar_hash=$4
[[ $tag =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || fail 'Expected a stable vX.Y.Z tag.'
[[ $source_sha =~ ^[0-9a-f]{40}$ ]] || fail 'Expected the tested Git commit SHA.'
[[ $dsc_hash =~ ^[0-9a-f]{64}$ && $tar_hash =~ ^[0-9a-f]{64}$ ]] || fail 'Expected both tested source SHA-256 digests.'

bot_user=${OBS_PRODUCTION_USER:-}
bot_password=${OBS_TESTED_RELEASE_PASSWORD:-}
unset OBS_PRODUCTION_USER OBS_TESTED_RELEASE_PASSWORD
[[ $bot_user =~ ^[A-Za-z0-9_.-]+$ && ${bot_user,,} != klondikemarlen ]] || fail 'Configure OBS_PRODUCTION_USER for the dedicated package bot.'
[[ -n $bot_password && $bot_password != *[[:cntrl:]]* && $bot_password != [[:space:]]* && $bot_password != *[[:space:]] ]] ||
  fail 'Configure a nonempty, single-line OBS_TESTED_RELEASE_PASSWORD for the package bot.'

package=omp-instance-control
repository=klondikemarlen/$package
project=home:klondikemarlen:$package
api=https://api.opensuse.org
source=/source/$project/$package
version=${tag#v}
dsc=${package}_$version.dsc
tarball=${package}_$version.tar.xz
git fetch --no-tags origin "refs/tags/$tag"
[[ $(git rev-parse --verify 'FETCH_HEAD^{commit}') == "$source_sha" ]] ||
  fail 'The current release tag does not match the tested commit.'
[[ $(git show "$source_sha:debian/changelog" | dpkg-parsechangelog -l- -SVersion) == "$version" ]] ||
  fail 'The tested commit and Debian changelog version differ.'

scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# Fetch only the named release asset. Stream its members to fixed paths, never extract archive paths.
mkdir "$scratch/release"
gh release download "$tag" --repo "$repository" --pattern ubuntu-source.tar --dir "$scratch/release"
bundle=$scratch/release/ubuntu-source.tar
[[ $(tar -tf "$bundle") == "$dsc"$'\n'"$tarball" ]] || fail 'The tagged release asset does not contain the expected source pair.'
for file in "$dsc" "$tarball"; do
  tar -xOf "$bundle" -- "$file" > "$scratch/release/$file"
done
pair_matches() {
  printf '%s  %s\n%s  %s\n' "$dsc_hash" "$dsc" "$tar_hash" "$tarball" | sha256sum --check --status -
}
(cd "$scratch/release" && pair_matches) || fail 'The release asset does not match both tested source digests.'

# The account must have maintainer access to this package only, not to the project.
printf '[general]\napiurl = %s\n[%s]\nuser = %s\npass = %s\n' "$api" "$api" "$bot_user" "$bot_password" > "$scratch/oscrc"
unset bot_password
run_osc() {
  # Do not inherit user/global OSC config, debug switches, credentials, or proxy variables.
  env -i HOME="$scratch" PATH="$PATH" LC_ALL=C osc --no-keyring --config "$scratch/oscrc" -A "$api" "$@" </dev/null 2>/dev/null
}

source_identity() {
  python3 -c '
import re
import sys
from xml.etree import ElementTree as ET

root = ET.parse(sys.stdin).getroot()
revision = root.get("rev", "")
srcmd5 = root.get("srcmd5", "")
if (
    root.tag != "directory"
    or root.find("linkinfo") is not None
    or root.find("serviceinfo") is not None
    or not re.fullmatch(r"[1-9][0-9]*", revision)
    or not re.fullmatch(r"[0-9a-f]{32}", srcmd5)
):
    raise SystemExit("Expected a direct committed OBS source revision.")
print(revision, srcmd5)
'
}

canonical_versions() {
  run_osc api "$source/_history" | python3 -c '
import sys
from xml.etree import ElementTree as ET

root = ET.parse(sys.stdin).getroot()
versions = [revision.findtext("version") for revision in root.findall("revision")]
if root.tag != "revisionlist" or not versions or not all(versions):
    raise SystemExit("Canonical OBS revision history is incomplete.")
print(*versions, sep="\n")
'
}

worktree=$scratch/package
run_osc checkout --unexpand-link --output-dir "$worktree" "$project" "$package" >/dev/null ||
  fail 'Could not check out the canonical OBS package; check its availability and the package bot credentials.'
cd "$worktree"
checked_out=$(source_identity < .osc/_files)
read -r previous_revision _ <<<"$checked_out"

shopt -s nullglob dotglob
descriptors=("${package}_"*.dsc)
[[ ${#descriptors[@]} == 1 ]] || fail 'The canonical OBS package does not contain exactly one source descriptor.'
previous_dsc=${descriptors[0]}
previous_version=$(awk '/^Version: / {print $2}' "$previous_dsc")
previous_tar=${package}_$previous_version.tar.xz
files=(*)
[[ ${#files[@]} == 3 && $previous_dsc == "${package}_$previous_version.dsc" && -f $previous_tar ]] ||
  fail 'The canonical OBS package does not contain just the expected direct source pair.'

history=$(canonical_versions)
while IFS= read -r published_version; do
  dpkg --compare-versions "$version" ge "$published_version" ||
    fail "Refusing stale version $version; canonical OBS has already reached $published_version."
  if dpkg --compare-versions "$version" eq "$published_version" &&
    ! dpkg --compare-versions "$version" eq "$previous_version"; then
    fail "Refusing to republish historical version $version after a canonical OBS rollback."
  fi
done <<<"$history"

if dpkg --compare-versions "$version" eq "$previous_version"; then
  pair_matches || fail "Refusing to replace version $version with changed source bytes."
  committed=$checked_out
  result='Already present with identical source bytes'
else
  dpkg --compare-versions "$version" gt "$previous_version" ||
    fail "Refusing stale version $version; canonical OBS currently contains $previous_version."
  run_osc rm "$previous_dsc" "$previous_tar" >/dev/null || fail 'Could not mark the superseded OBS pair for removal.'
  mv "$scratch/release/$dsc" "$scratch/release/$tarball" .
  run_osc add "$dsc" "$tarball" >/dev/null || fail 'Could not mark the exact release pair for addition.'

  # One native OSC transaction. Do not update or retry an outdated checkout: rerun from fresh state.
  run_osc commit --skip-local-service-run -m "Release $version from $source_sha" >/dev/null ||
    fail 'OBS commit failed (the checkout may be outdated). Inspect the canonical revision before retrying this release.'
  committed=$(source_identity < .osc/_files)
  read -r committed_revision _ <<<"$committed"
  [[ $committed_revision == "$((previous_revision + 1))" ]] ||
    fail 'A concurrent OBS revision intervened during commit; inspect the canonical package before retrying.'
  result='Submitted exact source bytes'
fi

read -r revision srcmd5 <<<"$committed"
for file in "$dsc" "$tarball"; do
  run_osc api "$source/$file?rev=$srcmd5" > "$scratch/release/$file" ||
    fail "Could not read back $file at committed OBS source $srcmd5."
done
(cd "$scratch/release" && pair_matches) || fail 'Committed OBS source bytes do not match the tested source pair.'
current=$(run_osc api "$source?rev=latest" | source_identity)
[[ $current == "$committed" ]] || fail 'The canonical OBS revision changed during publication.'

printf '%s: %s at OBS revision %s (%s).\n' "$result" "$tag" "$revision" "$srcmd5"
if [[ -n ${GITHUB_OUTPUT:-} ]]; then
  printf 'revision=%s\nsrcmd5=%s\n' "$revision" "$srcmd5" >> "$GITHUB_OUTPUT"
fi
