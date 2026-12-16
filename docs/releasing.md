# Releasing

This page is for maintainers.

## One-time setup

These need a repository admin.

- Create a GitHub environment named `release`. Give it required reviewers, so that no release runs without a person approving it.
- Add the secret `TAP_PAT`. It is a token with write access to the Homebrew tap (`trustabl/homebrew-tap`) and the Scoop bucket (`trustabl/scoop-bucket`). A full release fails without it.
- Optional macOS signing. Five secrets: `MACOS_SIGN_P12` (the Developer ID Application certificate, a `.p12` file, as base64 text), `MACOS_SIGN_PASSWORD` (the password of that file), `MACOS_NOTARY_ISSUER_ID`, `MACOS_NOTARY_KEY_ID` and `MACOS_NOTARY_KEY` (the App Store Connect API key, a `.p8` file, as base64 text). To get the base64 text of a file, run `base64 -w0 < file` on Linux or `base64 -i file` on macOS.
- Optional Windows signing, done with jsign. Three variables: `WINDOWS_SIGN_STORETYPE` (the jsign store type of the signing service), `WINDOWS_SIGN_KEYSTORE` and `WINDOWS_SIGN_ALIAS` (what that store type asks for). One secret: `WINDOWS_SIGN_STOREPASS` (the password or credentials for the service). For Azure Trusted Signing, as an example, these are `TRUSTEDSIGNING`, the service endpoint, `<account>/<profile>`, and the credentials as `<tenantId>|<clientId>|<clientSecret>`. One more variable: `WINDOWS_SIGN_TSAURL`, the timestamp server. Set it unless the signing service adds a timestamp by itself, as Azure Trusted Signing does. A signature with no timestamp stops being valid when its certificate expires.
- Turn on private vulnerability reporting, so that `SECURITY.md` is accurate.
- Turn on branch protection for `main`: pull requests only, and the CI checks must pass.

## Cut a release

1. Make sure the commit you want is on `main` and CI is green.
2. Tag it `vX.Y.Z` and push the tag.

A tag with a dash in it, such as `v0.1.0-rc.1`, is a prerelease. A prerelease does not touch the tap or the bucket.

Push one tag at a time, and let its run finish before you push the next. Release runs go one after another, and GitHub keeps only the newest run that is waiting: a third tag would cancel the second.

## What the workflow does

1. Checks out the full history.
2. Checks that the tagged commit is on `main`.
3. Runs the preflight script. It checks the tag name and the settings, and stops before anything is built when one is wrong. It names what is missing and never prints a value.
4. Runs `go test ./...` and the vulnerability check.
5. Installs syft, and jsign when Windows signing is on.
6. Runs goreleaser. It builds the binaries, signs them when signing is on, writes the archives, the checksums and the SBOMs, creates the GitHub release, and updates the tap and the bucket for a full release.
7. Attests every file listed in `checksums.txt`.
8. Runs the `verify` job on Linux, macOS and Windows. It downloads the release, checks every attestation, checks the files and the binary, and checks the signatures when signing is on.

## Turn on signing

Signing for a platform turns on when its settings are present: the five macOS secrets, or the three Windows variables. When only some of them are present, the preflight fails and names the missing ones. It does not check `WINDOWS_SIGN_STOREPASS` or `WINDOWS_SIGN_TSAURL`. The release notes change by themselves: the signing paragraph says which platforms are signed.

## After a release

- Check that the `verify` job is green. It runs after the release is published, so a failure means a bad release is already public. Fix the cause, release a new patch version, and then delete the bad release. Never move a published tag.
- Run `brew install trustabl/tap/trustabl-discover`.
- Run `scoop bucket add trustabl https://github.com/trustabl/scoop-bucket`, then `scoop install trustabl-discover`.
- After the first release, add the install commands to the README.
- Pin the recipes in `docs/recipes` to the release, and open a pull request with the result. On Linux, download `checksums.txt` and the two archives the recipes install, check them, then run the pin script:

  ```sh
  v=<version>
  gh release download "v$v" --repo trustabl/shadow-ai --pattern checksums.txt \
    --pattern "trustabl-discover_${v}_linux_amd64.tar.gz" --pattern "trustabl-discover_${v}_darwin_all.tar.gz"
  sha256sum --check --ignore-missing checksums.txt
  for f in trustabl-discover_"$v"_*.tar.gz; do
    gh attestation verify "$f" --repo trustabl/shadow-ai \
      --signer-workflow trustabl/shadow-ai/.github/workflows/release.yml
  done
  bash scripts/pin-recipes.sh "$v" checksums.txt
  ```

  The script writes the version and each archive's SHA-256 into every recipe, and the version into the GitHub recipes' steps. `scripts/test-recipes.sh` checks the result in CI.

## Tool pins

Dependabot bumps the GitHub Actions and the Go modules. These are bumped by hand:

- goreleaser (`v2.16.0`), in both workflows.
- syft (`v1.28.0`), in both workflows.
- staticcheck (`v0.8.2`), in `ci.yml`. It moves with the Go floor.
- govulncheck (`v1.11.0`), in both workflows.
- actionlint (`v1.7.12`), in `ci.yml`.
- jsign (`7.6`) and its checksum, in `release.yml`.
- The Analyzer (`0.1.19`) and its SHA-256, in every recipe under `docs/recipes`: `AV` and `AS`, or `V` and `S` in the GitHub recipes' Analyzer step. `scripts/test-recipes.sh` fails when the recipes disagree.

## Local dry run

```sh
goreleaser release --snapshot --clean --skip=publish
bash scripts/verify-release.sh dist "$(jq -r .version dist/metadata.json)"
```

## Not yet run for real

These parts run for the first time with the first release. Until then they are untested:

- Publishing to the tap and the bucket.
- The attestation step.
- The `verify` job.
- macOS signing and notarization.
- Windows signing.
- The CI and MDM recipes in `docs/recipes`. Each page says whether its recipe has run for real.
