#!/usr/bin/env bash
# Pin the recipes in docs/recipes to a Trustabl Discover release. In each
# script that checks the archive it downloads, V= gets the version and the
# SHA-256 line beside it (S= or SHA=) gets that archive's checksum from the
# release's checksums.txt; in a PowerShell script, $V and $SHA do. The GitHub
# recipes get the version in their step names, release tag and archive names.
#
# Usage: pin-recipes.sh VERSION CHECKSUMS [RECIPES_DIR]
#   VERSION      the release version without the v, for example 1.2.3
#   CHECKSUMS    the release's checksums.txt, checked as docs/releasing.md says
#   RECIPES_DIR  the recipes folder; docs/recipes by default
set -euo pipefail

die() { echo "pin-recipes: $*" >&2; exit 1; }

[ $# -ge 2 ] && [ $# -le 3 ] || die "usage: pin-recipes.sh VERSION CHECKSUMS [RECIPES_DIR]"
version=$1
sums=$2
here=$(cd "$(dirname "$0")" && pwd)
dir=${3:-$here/../docs/recipes}

[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] ||
  die "VERSION must look like 1.2.3, without the v: $version"
[ -f "$sums" ] || die "no checksums file: $sums"
[ -d "$dir" ] || die "no recipes folder: $dir"

# sha_of NAME prints the checksum checksums.txt gives for the file NAME.
sha_of() {
  local s
  s=$(awk -v n="$1" '$2 == n || $2 == "*" n { print $1; exit }' "$sums")
  [[ $s =~ ^[0-9a-f]{64}$ ]] || die "$sums has no SHA-256 for $1"
  printf '%s\n' "$s"
}

# edit FILE EXPRESSION rewrites FILE in place with one sed -E expression.
edit() {
  sed -E -i.pin-bak "$2" "$1"
  rm -f -- "$1.pin-bak"
}

pinned=0
while IFS= read -r -d '' f; do
  case $f in *.md) continue ;; esac
  touched=0

  # A script that checks the archive it downloads names it on its A= line.
  if grep -Eq '^[[:space:]]*(- )?A=trustabl-discover_\$\{V\}_' "$f"; then
    name=$(sed -nE 's/^[[:space:]]*(- )?A=trustabl-discover_\$\{V\}_([a-z0-9_]+\.(tar\.gz|zip))$/\2/p' "$f")
    [ -n "$name" ] && [[ $name != *$'\n'* ]] || die "$f: cannot read the archive name on its one A= line"
    sum=$(sha_of "trustabl-discover_${version}_$name")
    grep -Eq '^[[:space:]]*(- )?V=' "$f" || die "$f has no V= line"
    grep -Eq '^[[:space:]]*(- )?(S|SHA)=[0-9a-f]{64}$' "$f" || die "$f has no SHA-256 line beside V="
    edit "$f" "s/^([[:space:]]*(- )?)V=.*/\1V=$version/"
    edit "$f" "s/^([[:space:]]*(- )?)(S|SHA)=[0-9a-f]{64}$/\1\3=$sum/"
    for v in $(sed -nE 's/^[[:space:]]*(- )?V=([^[:space:]]+)$/\2/p' "$f"); do
      [ "$v" = "$version" ] || die "$f: V= still says $v"
    done
    grep -Eq "^[[:space:]]*(- )?(S|SHA)=$sum\$" "$f" || die "$f: its SHA-256 line was not pinned"
    touched=1
  fi

  # A PowerShell script names its archive on its $A = line.
  if grep -Eq '^[[:space:]]*[$]A = "trustabl-discover_[$][{]V[}]_' "$f"; then
    name=$(sed -nE 's/^[[:space:]]*[$]A = "trustabl-discover_[$][{]V[}]_([a-z0-9_]+[.]zip)"$/\1/p' "$f")
    [ -n "$name" ] && [[ $name != *$'\n'* ]] || die "$f: cannot read the archive name on its one \$A line"
    sum=$(sha_of "trustabl-discover_${version}_$name")
    grep -Eq "^[[:space:]]*[\$]V = '" "$f" || die "$f has no \$V line"
    grep -Eq "^[[:space:]]*[\$]SHA = '[0-9a-f]{64}'\$" "$f" || die "$f has no SHA-256 line beside \$V"
    edit "$f" "s/^([[:space:]]*)[\$]V = '[^']*'\$/\\1\$V = '$version'/"
    edit "$f" "s/^([[:space:]]*)[\$]SHA = '[0-9a-f]{64}'\$/\\1\$SHA = '$sum'/"
    for v in $(sed -nE "s/^[[:space:]]*[\$]V = '([^']*)'\$/\\1/p" "$f"); do
      [ "$v" = "$version" ] || die "$f: \$V still says $v"
    done
    grep -Eq "^[[:space:]]*[\$]SHA = '$sum'\$" "$f" || die "$f: its SHA-256 line was not pinned"
    touched=1
  fi

  # The version in step names, the release tag and archive names.
  if grep -Eq 'Install Trustabl Discover |gh release download v[^ ]+ --repo trustabl/shadow-ai' "$f"; then
    edit "$f" "s/(Install Trustabl Discover )[^ ]+/\1$version/g"
    edit "$f" "s/(gh release download v)[^ ]+( --repo trustabl\/shadow-ai)/\1$version\2/g"
    edit "$f" "s/trustabl-discover_[^_ \$]+_linux_amd64/trustabl-discover_${version}_linux_amd64/g"
    touched=1
  fi

  [ "$touched" -eq 1 ] || continue
  for v in \
    $(sed -nE 's/.*Install Trustabl Discover ([^ ]+).*/\1/p' "$f") \
    $(sed -nE 's/.*gh release download v([^ ]+) --repo trustabl\/shadow-ai.*/\1/p' "$f") \
    $(sed -nE 's/.*trustabl-discover_([^_ $]+)_linux_amd64.*/\1/p' "$f"); do
    [ "$v" = "$version" ] || die "$f still names version $v"
  done
  if grep -Eq "(^|[=[:space:]'])0{64}'?\$" "$f"; then
    die "$f still has a SHA-256 of zeros"
  fi
  echo "pinned ${f#"$dir"/}"
  pinned=$((pinned + 1))
done < <(find "$dir" -type f -print0 | sort -z)

[ "$pinned" -gt 0 ] || die "found no recipe to pin in $dir"
echo "pin-recipes: pinned $pinned recipes to $version"
