#!/usr/bin/env bash
# Runs from the default branch after the read-only producer finishes.
set -euo pipefail

fail() { echo "$*" >&2; exit 1; }
run=$(jq -ce '.workflow_run | select(.path == ".github/workflows/prepare-obs-source.yml")' "$GITHUB_EVENT_PATH")
run_id=$(jq -r '.id' <<<"$run")
attempt=$(jq -r '.run_attempt' <<<"$run")
run_sha=$(jq -r '.head_sha' <<<"$run")

on_main() { git rev-list --first-parent origin/main | grep -Fx "$1" >/dev/null; }
on_main "$run_sha" || fail 'The producer workflow did not run at a reviewed mainline commit.'
artifact=$(gh api --paginate "repos/$GH_REPO/actions/runs/$run_id/artifacts" \
  --jq '.artifacts[] | select(.expired == false) | .name' | grep -E "^obs-source-v[0-9]+\.[0-9]+\.[0-9]+-$attempt$")
tag=${artifact#obs-source-}
tag=${tag%-"$attempt"}
[[ $tag =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || fail 'Expected one versioned artifact.'
source_sha=$(git rev-parse --verify "refs/tags/$tag^{commit}")
on_main "$source_sha" || fail 'The release tag is not on main.'
if [[ $(jq -r '.event' <<<"$run") == push ]]; then
  [[ $source_sha == "$run_sha" && $tag == "$(jq -r '.head_branch' <<<"$run")" ]] || fail 'Release tag differs from the triggering push.'
fi
version=${tag#v}
[[ $(git show "$source_sha:debian/changelog" | dpkg-parsechangelog -l- -SVersion) == "$version" ]] || fail 'Tag and Debian version differ.'

scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
cd "$scratch"
gh run download "$run_id" -n "$artifact" --dir inputs
cd inputs
dsc=omp-instance-control_$version.dsc
tarball=omp-instance-control_$version.tar.xz
for file in "$dsc" "$tarball" SHA256SUMS; do
  [[ -f $file && ! -L $file ]] || fail "Missing expected regular file: $file"
done
{ printf '# source-sha: %s\n' "$source_sha"; sha256sum "$dsc" "$tarball"; } | cmp - SHA256SUMS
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
  printf 'dsc=%s\n' "$(sha256sum "$dsc" | cut -d' ' -f1)"
  printf 'tar=%s\n' "$(sha256sum "$tarball" | cut -d' ' -f1)"
} >> "$GITHUB_OUTPUT"
