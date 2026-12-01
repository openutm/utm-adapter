#!/usr/bin/env bash
# Upload verified build artifacts to the GitHub release for the current tag.
set -euo pipefail

component=$1
directory=$2
shopt -s nullglob
assets=("$directory"/*.{zip,tar.gz,exe,AppImage,dmg,build.json,sha256})
if (( ${#assets[@]} == 0 )); then
  echo "::error::No release assets found in $directory"
  exit 1
fi

release=( "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" )
if ! published=$(gh release view "${release[@]}" --json assets --jq '.assets[] | [.name, .digest] | @tsv'); then
  if [[ $component != desktop ]]; then
    echo "::error::The desktop release must exist before attaching GCS downloads"
    exit 1
  fi
  gh release create "${release[@]}" --verify-tag --draft \
    --title "Digital Airspace Connector $RELEASE_TAG" --notes-file COMPATIBILITY.md
  published=
fi

missing=()
expected=()
for asset in "${assets[@]}"; do
  name=${asset##*/}
  checksum=$(sha256sum "$asset")
  entry="$name"$'\t'"sha256:${checksum%% *}"
  expected+=("$entry")
  if grep -Fxq "$entry" <<< "$published"; then
    continue
  fi
  if cut -f1 <<< "$published" | grep -Fxq "$name"; then
    echo "::error::Existing release asset differs: $name"
    exit 1
  fi
  missing+=("$asset")
done

if (( ${#missing[@]} )); then
  gh release upload "${release[@]}" "${missing[@]}"
fi
published=$(gh release view "${release[@]}" --json assets --jq '.assets[] | [.name, .digest] | @tsv')
for entry in "${expected[@]}"; do
  if ! grep -Fxq "$entry" <<< "$published"; then
    echo "::error::Release asset missing or checksum differs: ${entry%%$'\t'*}"
    exit 1
  fi
done

if [[ $component == desktop ]]; then
  draft=$(gh release view "${release[@]}" --json isDraft --jq .isDraft)
  if [[ $draft == true ]]; then
    gh release edit "${release[@]}" --draft=false
  fi
fi
