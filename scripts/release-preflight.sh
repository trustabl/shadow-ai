#!/usr/bin/env bash
# Check a release before anything is built or published.
# Usage: release-preflight.sh NOTES_FILE   (run from the repo root)
# Writes macos_signed, windows_signed, prerelease and packages to $GITHUB_OUTPUT,
# and the release notes to NOTES_FILE: the tag's reviewed notes from
# docs/release-notes, then the verify section. Prints names of settings, never
# values.
set -euo pipefail

fail() { echo "release-preflight: $*" >&2; exit 1; }
[ $# -eq 1 ] || fail "usage: release-preflight.sh NOTES_FILE"
notes=$1
out=${GITHUB_OUTPUT:-/dev/null}
tag=${GITHUB_REF_NAME:-}
repo=${GITHUB_REPOSITORY:-trustabl/shadow-ai}

if ! printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
  fail "tag '$tag' is not a version tag like v1.2.3 or v1.2.3-rc.1"
fi

# The tag is checked above, so it holds no slash and the path stays in the folder.
reviewed="docs/release-notes/$tag.md"
[ -f "$reviewed" ] || fail "no release notes for $tag: commit $reviewed before you tag"
grep -q '[^[:space:]]' "$reviewed" || fail "$reviewed is empty"
if grep -q '^## Verify this release' "$reviewed"; then
  fail "$reviewed has a verify section, remove it: the preflight adds one"
fi

prerelease=false
case "$tag" in *-*) prerelease=true ;; esac

# Homebrew and Scoop take full releases only, and their repositories need a token.
packages=true
if [ "$prerelease" = true ]; then
  packages=false
elif [ -z "${TAP_PAT:-}" ]; then
  packages=false
  echo "::warning::TAP_PAT is not set, so this release leaves out Homebrew and Scoop"
fi

# all-or-none: prints "true" or "false", or fails and names what is missing
group_state() {
  local label=$1 set=0 missing="" name
  shift
  for name in "$@"; do
    if [ -n "${!name:-}" ]; then set=$((set + 1)); else missing="$missing $name"; fi
  done
  if [ "$set" -eq 0 ]; then echo false; return; fi
  if [ -n "$missing" ]; then fail "$label signing is half set, missing:$missing"; fi
  echo true
}

macos=$(group_state macOS MACOS_SIGN_P12 MACOS_SIGN_PASSWORD MACOS_NOTARY_ISSUER_ID MACOS_NOTARY_KEY_ID MACOS_NOTARY_KEY)
windows=$(group_state Windows WINDOWS_SIGN_STORETYPE WINDOWS_SIGN_KEYSTORE WINDOWS_SIGN_ALIAS)

if [ "$macos" = true ] && [ "$windows" = true ]; then
  para="The macOS binary is signed with an Apple Developer ID and notarized, and the Windows binaries carry a code signature."
elif [ "$macos" = true ]; then
  para="The macOS binary is signed with an Apple Developer ID and notarized. The Windows binaries are checksummed and attested, and do not carry a code signature."
elif [ "$windows" = true ]; then
  para="The Windows binaries carry a code signature. The macOS binary is checksummed and attested, and does not carry an Apple Developer ID signature."
else
  para="These binaries are checksummed and attested. They do not carry an Apple Developer ID signature or a Windows code signature."
fi

{
  echo "macos_signed=$macos"
  echo "windows_signed=$windows"
  echo "prerelease=$prerelease"
  echo "packages=$packages"
} >> "$out"

# One file, because goreleaser's --release-notes ignores --release-footer.
{
  printf '%s\n\n' "$(cat "$reviewed")"
  cat <<FOOT
## Verify this release

Every archive and SBOM in this release is listed in \`checksums.txt\` and has a build attestation. To check a download:

\`\`\`sh
sha256sum --check --ignore-missing checksums.txt
gh attestation verify <file> --repo $repo \\
  --signer-workflow $repo/.github/workflows/release.yml
\`\`\`

$para

More in [docs/verifying-releases.md](https://github.com/$repo/blob/main/docs/verifying-releases.md).
FOOT
} > "$notes"
