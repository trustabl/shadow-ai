#!/usr/bin/env bash
# Check a release directory: files, checksums and a working binary.
# Usage: verify-release.sh DIR VERSION [EXTRACT_DIR]
set -euo pipefail

fail() { echo "verify-release: $*" >&2; exit 1; }
[ $# -ge 2 ] || fail "usage: verify-release.sh DIR VERSION [EXTRACT_DIR]"
dir=$1
version=$2
extract=${3:-}
[ -d "$dir" ] || fail "no such directory: $dir"

prefix="trustabl-discover_${version}"
archives="${prefix}_linux_amd64.tar.gz ${prefix}_linux_arm64.tar.gz ${prefix}_darwin_all.tar.gz ${prefix}_windows_amd64.zip ${prefix}_windows_arm64.zip"
sboms="${prefix}_linux_amd64.sbom.spdx.json ${prefix}_linux_arm64.sbom.spdx.json ${prefix}_darwin_all.sbom.spdx.json ${prefix}_windows_amd64.sbom.spdx.json ${prefix}_windows_arm64.sbom.spdx.json"
files="$archives $sboms checksums.txt"

# Step 1: every file exists.
for f in $files; do
  [ -f "$dir/$f" ] || fail "missing file: $f"
done
echo "ok: all 11 release files exist"

# Step 2: every file except checksums.txt is listed in checksums.txt.
for f in $archives $sboms; do
  grep -q "  $f\$" "$dir/checksums.txt" || fail "not listed in checksums.txt: $f"
done
echo "ok: all 10 files are listed in checksums.txt"

# Step 3: the checksums hold.
if command -v sha256sum >/dev/null 2>&1; then
  (cd "$dir" && sha256sum -c checksums.txt >/dev/null) || fail "checksum mismatch"
else
  (cd "$dir" && shasum -a 256 -c checksums.txt >/dev/null) || fail "checksum mismatch"
fi
echo "ok: checksums match"

# Step 4: the archive for this machine unpacks with the expected files.
case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  MINGW* | MSYS* | CYGWIN*) os=windows ;;
  *) fail "unsupported OS: $(uname -s)" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) fail "unsupported CPU: $(uname -m)" ;;
esac
[ "$os" = darwin ] && arch=all
bin=trustabl-discover
if [ "$os" = windows ]; then
  archive="${prefix}_${os}_${arch}.zip"
  bin=trustabl-discover.exe
else
  archive="${prefix}_${os}_${arch}.tar.gz"
fi

if [ -z "$extract" ]; then
  extract=$(mktemp -d)
  trap 'rm -rf "$extract"' EXIT
else
  mkdir -p "$extract"
fi
if [ "$os" = windows ] && command -v unzip >/dev/null 2>&1; then
  unzip -q -o "$dir/$archive" -d "$extract" || fail "cannot unpack $archive"
elif [ "$os" = windows ]; then
  # Git for Windows has no unzip. The tar that Windows ships reads zip files.
  wintar="$(cygpath -u "${SYSTEMROOT:-C:\\Windows}")/System32/tar.exe"
  [ -x "$wintar" ] || fail "cannot unpack $archive: no unzip, and no $wintar"
  "$wintar" -xf "$(cygpath -w "$dir/$archive")" -C "$(cygpath -w "$extract")" ||
    fail "cannot unpack $archive"
else
  tar -xzf "$dir/$archive" -C "$extract" || fail "cannot unpack $archive"
fi
for f in "$bin" LICENSE NOTICE README.md THIRD_PARTY_NOTICES.md; do
  [ -f "$extract/$f" ] || fail "$archive does not hold $f"
done
echo "ok: $archive unpacks with the binary and the four text files"

# Step 5: the binary reports the expected version.
first=$("$extract/$bin" version | head -n 1 | tr -d '\r')
[ "$first" = "Trustabl Discover $version" ] || fail "version line is '$first', want 'Trustabl Discover $version'"
echo "ok: $bin reports $version"
