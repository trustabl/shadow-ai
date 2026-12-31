#!/bin/sh
# Trustabl Discover: scan this machine and send the report to the Console, as root.
# Intune runs it every day. The token is never printed.
set -eu
umask 077

# The archive's SHA-256 sits beside V. Change both together.
V=1.0.0-alpha.2
SHA=07415513c44d402531fbb9e3a326a342c12fb0140a08e259f73495bdf5bec52b
DIR=/opt/trustabl-discover
BIN="$DIR/trustabl-discover"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK" "$DIR/report.json"' EXIT
mkdir -p "$DIR"

HAVE=$("$BIN" version 2>/dev/null | sed -n '1s/^Trustabl Discover //p' || true)
if [ "$HAVE" != "$V" ]; then
  A=trustabl-discover_${V}_linux_amd64.tar.gz
  curl -fsSL -o "$WORK/$A" \
    "https://github.com/trustabl/shadow-ai/releases/download/v$V/$A"
  echo "$SHA  $WORK/$A" | sha256sum -c -
  tar -xzf "$WORK/$A" -C "$DIR" --no-same-owner trustabl-discover
fi

# Exit code 5: part of the machine was not read. Send what was read.
"$BIN" endpoint --person-domain corp.test --interval-seconds 86400 \
  > "$DIR/report.json" || { rc=$?; [ "$rc" -eq 5 ] || exit "$rc"; }

TOKEN=$(cat /etc/trustabl/collector-token)
touch "$DIR/last-attempt"
TRUSTABL_COLLECTOR_TOKEN=$TOKEN \
  "$BIN" push "$DIR/report.json" --to https://console.corp.test
