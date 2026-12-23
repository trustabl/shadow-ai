# Verifying releases

This page is for users and security teams. It shows how to check that a Trustabl Discover download is the file this project built.

## What a release holds

Each release has these files:

- One archive per platform: `trustabl-discover_<version>_linux_amd64.tar.gz`, `_linux_arm64.tar.gz`, `_darwin_all.tar.gz` (macOS, Intel and Apple silicon in one binary), `_windows_amd64.zip` and `_windows_arm64.zip`.
- One SBOM per binary: `trustabl-discover_<version>_<os>_<arch>.sbom.spdx.json`.
- `checksums.txt`, which lists the SHA-256 checksum of every file above.

Each archive holds the `trustabl-discover` binary, `LICENSE`, `NOTICE`, `README.md` and `THIRD_PARTY_NOTICES.md`.

## Check the checksum

Download the archive and `checksums.txt` into the same folder.

On Linux:

```sh
sha256sum --check --ignore-missing checksums.txt
```

On macOS:

```sh
shasum -a 256 trustabl-discover_<version>_darwin_all.tar.gz
grep trustabl-discover_<version>_darwin_all.tar.gz checksums.txt
```

On Windows (PowerShell):

```powershell
Get-FileHash .\trustabl-discover_<version>_windows_amd64.zip -Algorithm SHA256
Select-String trustabl-discover_<version>_windows_amd64.zip checksums.txt
```

On macOS and Windows, the two values must be the same.

## Check the attestation

Every file listed in `checksums.txt` has a build attestation. You need the GitHub CLI (`gh`).

```sh
gh attestation verify <file> --repo trustabl/shadow-ai \
  --signer-workflow trustabl/shadow-ai/.github/workflows/release.yml
```

A pass means the release workflow in this repository built the file. To also check which tag it was built from, add `--source-ref refs/tags/v<version>`.

Keep the `--signer-workflow` option. Without it, a pass only means that some workflow in this repository built the file.

## Check the Docker image

The image has a build attestation too. The image workflow made it, so the command names that one:

```sh
gh attestation verify oci://ghcr.io/trustabl/trustabl-discover:<version> \
  --repo trustabl/shadow-ai \
  --signer-workflow trustabl/shadow-ai/.github/workflows/image.yml
```

That workflow takes the Linux archives from the release, checks their checksums and attestations, and puts the program in the image unchanged.

## SBOM files

Each binary has an SBOM in SPDX JSON format. It lists the Go modules built into that binary. Any SPDX tool can read it.

## Code signing

Release binaries are checksummed and attested. They do not carry an Apple Developer ID signature or a Windows code signature yet. When a release does, its notes say so, and this page will list the signing identities.

## macOS and the quarantine flag

macOS may block a binary that you downloaded in a browser, because it is not notarized. Installing with Homebrew avoids this. For a manual download, remove the quarantine flag after you have checked the checksum:

```sh
xattr -d com.apple.quarantine ./trustabl-discover
```
