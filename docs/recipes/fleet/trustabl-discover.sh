#!/bin/sh
# Trustabl Discover: scan this Mac and send the report to the Console, as root.
# Only the TOKEN line differs between MDMs. The token is never printed.
set -eu
umask 077

# The archive's SHA-256 sits beside V. Change both together.
V=1.0.0-alpha.2
SHA=d4f4becb5070a7d532dde01910fa80e4afd1e4ec5d38497249eb454591aaf5d4
DIR="/Library/Application Support/Trustabl Discover"
BIN="$DIR/trustabl-discover"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK" "$DIR/report.json"' EXIT
mkdir -p "$DIR"

HAVE=$("$BIN" version 2>/dev/null | sed -n '1s/^Trustabl Discover //p' || true)
if [ "$HAVE" != "$V" ]; then
  A=trustabl-discover_${V}_darwin_all.tar.gz
  curl -fsSL -o "$WORK/$A" \
    "https://github.com/trustabl/shadow-ai/releases/download/v$V/$A"
  echo "$SHA  $WORK/$A" | shasum -a 256 -c -
  tar -xzf "$WORK/$A" -C "$DIR" --no-same-owner trustabl-discover
fi

# Exit code 5: part of the Mac was not read. Send what was read.
"$BIN" endpoint --person-domain corp.test --interval-seconds 86400 \
  > "$DIR/report.json" || { rc=$?; [ "$rc" -eq 5 ] || exit "$rc"; }

TOKEN="$FLEET_SECRET_TRUSTABL_COLLECTOR_TOKEN"
touch "$DIR/last-attempt"
TRUSTABL_COLLECTOR_TOKEN=$TOKEN \
  "$BIN" push "$DIR/report.json" --to https://console.corp.test
