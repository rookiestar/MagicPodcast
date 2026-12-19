#!/bin/bash
# Stage the official upload-artifact v7 action from a verified local archive.
set -euo pipefail
umask 077
revision=cf430e030ddbb5b0abf93d22962f4752f3646cd9
digest=082ff3f390265f902386d7fc59c52d91fdd8e9d36d4bb5fdc94f44a70ec04b75
cache="$HOME/Library/Caches/MagicPodcast/actions"
archive="$cache/upload-$revision.tgz"
mkdir -p "$cache"
temp="$(mktemp "$cache/fetch.XXXXXXXX")"
trap 'rm -f "$temp"' EXIT
verify() {
  [ "$(shasum -a 256 "$1" | cut -d" " -f1)" = "$digest" ]
}
if [ -f "$archive" ] && cp "$archive" "$temp" && verify "$temp"; then
  echo 'upload-artifact cache hit'
else
  curl --fail --silent --show-error --max-time 150 \
    "https://codeload.github.com/actions/upload-artifact/tar.gz/$revision" -o "$temp"
  verify "$temp" || { echo 'Unexpected upload-artifact archive' >&2; exit 1; }
  cp "$temp" "$archive"
fi
mkdir .release-upload
tar -xzf "$temp" -C .release-upload --strip-components 1 \
  "upload-artifact-$revision/action.yml" "upload-artifact-$revision/dist/upload/index.js"
