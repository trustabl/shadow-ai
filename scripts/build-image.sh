#!/usr/bin/env bash
# Build the Docker image from a release folder's Linux archives.
# Usage: build-image.sh DIR VERSION REVISION [docker buildx build options]
set -euo pipefail

fail() { echo "build-image: $*" >&2; exit 1; }
[ $# -ge 3 ] || fail "usage: build-image.sh DIR VERSION REVISION [docker buildx build options]"
dir=$1
version=$2
revision=$3
shift 3

here=$(cd "$(dirname "$0")" && pwd)
context=$(mktemp -d)
trap 'rm -rf "$context"' EXIT
for arch in amd64 arm64; do
  archive="$dir/trustabl-discover_${version}_linux_$arch.tar.gz"
  [ -f "$archive" ] || fail "missing file: $archive"
  mkdir -p "$context/linux/$arch"
  tar -xz -C "$context/linux/$arch" < "$archive" || fail "cannot unpack $archive"
done
cp "$here"/../docker/* "$context/"

# No provenance or SBOM entries in the image index: some registries and
# marketplaces take them for a platform they do not know. The image workflow
# attests the image instead.
docker buildx build "$context" --provenance=false --sbom=false \
  --build-arg VERSION="$version" --build-arg REVISION="$revision" "$@"
