#!/usr/bin/env bash
# Uploads the templates to their release if anything is missing there. Safe to
# repeat after a failure. Usage: publish-templates.sh <release tag> <commit>
set -euo pipefail
tag=$1 commit=$2
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/published"

if gh release view "$tag" >/dev/null 2>&1; then
  gh release download "$tag" --dir "$work/published"
  go run ./tools/release templates -published "$work/published" -out "$work/new"
  # The index goes last, so it never lists a file that is missing.
  for file in "$work"/new/templates-*.zip "$work/new/index.json"; do
    if [ -e "$file" ]; then gh release upload "$tag" "$file" --clobber; fi
  done
else
  go run ./tools/release templates -published "$work/published" -out "$work/new"
  # Creating it together with its files means it never exists without them.
  gh release create "$tag" "$work"/new/* --target "$commit" --prerelease --latest=false \
    --title "Templates" --notes "Template bundles that northstar downloads. Not a version of the tool."
fi
