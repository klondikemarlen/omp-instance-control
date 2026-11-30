#!/usr/bin/env bash
# Runs from the default branch after the read-only producer finishes.
set -euo pipefail

fail() { echo "$*" >&2; exit 1; }
run=$(jq -ce '.workflow_run | select(
  .path == ".github/workflows/prepare-obs-source.yml" and
  .name == "Test and Prepare Ubuntu Release Sources" and
  .event == "push" and .conclusion == "success"
)' "$GITHUB_EVENT_PATH") || fail 'Expected a successful tag-push run of the release test workflow.'
run_id=$(jq -r '.id' <<<"$run")
attempt=$(jq -r '.run_attempt' <<<"$run")
source_sha=$(jq -r '.head_sha' <<<"$run")
tag=$(jq -r '.head_branch' <<<"$run")
[[ $tag =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || fail 'Expected a stable vX.Y.Z release tag.'
git fetch --no-tags origin refs/heads/main:refs/remotes/origin/main "refs/tags/$tag:refs/release-input/tag"
[[ $(git rev-parse --verify 'refs/release-input/tag^{commit}') == "$source_sha" ]] ||
  fail 'The current release tag does not match the tested commit.'
git rev-list --first-parent origin/main | grep -Fx "$source_sha" >/dev/null ||
  fail 'The tested commit is not on main.'
version=${tag#v}
[[ $(git show "$source_sha:debian/changelog" | dpkg-parsechangelog -l- -SVersion) == "$version" ]] || fail 'Tag and Debian version differ.'

scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
cd "$scratch"
gh run download "$run_id" -n "tested-ubuntu-source-$tag-$attempt" --dir inputs
cd inputs
dsc=omp-instance-control_$version.dsc
tarball=omp-instance-control_$version.tar.xz
for file in "$dsc" "$tarball" SHA256SUMS; do
  [[ -f $file && ! -L $file ]] || fail "Missing expected regular file: $file"
done
dsc_hash=$(sha256sum "$dsc" | cut -d' ' -f1)
tar_hash=$(sha256sum "$tarball" | cut -d' ' -f1)
printf '# tested-source-sha: %s\n%s  %s\n%s  %s\n' "$source_sha" "$dsc_hash" "$dsc" "$tar_hash" "$tarball" |
  cmp - SHA256SUMS ||
  fail 'The source artifact does not match the tested commit and both source digests.'
cat SHA256SUMS
# Stable bundle bytes let a retry compare against the existing asset without overwriting it.
tar --format=ustar --mtime=@0 --owner=0 --group=0 --numeric-owner --mode=0644 \
  -cf ../ubuntu-source.tar "$dsc" "$tarball"

latest=$(gh api "repos/$GH_REPO/releases/latest" --jq .tag_name)
[[ $latest =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'Cannot compare the current latest release.'
if [[ $latest != "$tag" ]]; then
  dpkg --compare-versions "$version" gt "${latest#v}" || fail 'Refusing to move the latest release backwards.'
  gh release create "$tag" ../ubuntu-source.tar --verify-tag --latest --title "$tag" \
    --notes "Debian source inputs for $source_sha. Ubuntu APT availability is verified separately."
fi
gh release download "$tag" -p ubuntu-source.tar -D ../published
cmp ../ubuntu-source.tar ../published/ubuntu-source.tar
[[ $(gh api "repos/$GH_REPO/releases/latest" --jq .tag_name) == "$tag" ]] || fail 'Another release is now latest.'
{
  printf 'tag=%s\n' "$tag"
  printf 'source_sha=%s\n' "$source_sha"
  printf 'dsc=%s\n' "$dsc_hash"
  printf 'tar=%s\n' "$tar_hash"
} >> "$GITHUB_OUTPUT"
