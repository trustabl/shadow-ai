#!/bin/sh
# Starts Trustabl Discover in its Docker image.
set -eu

scan=no
case "${1:-}" in
  -h | --help | --version) ;;
  # The discovery run. A container sees only itself, and a scan of it would
  # count as a machine read in full, so the machine scan is left out.
  "" | -*)
    scan=yes
    set -- --no-endpoint "$@"
    ;;
  code) scan=yes ;;
  # Doctor looks at the rules as they are, and asks nobody for newer ones.
  doctor) scan=look ;;
esac

# The Analyzer reads its signed detection rules from the home folder.
image_rules=/usr/share/trustabl/bundles
rules=$HOME/.cache/trustabl/bundles

# expired DIR: DIR holds no rules, or their last day has passed.
expired() {
  until=$(sed -n 's/.*"expires":"\([^"]*\)".*/\1/p' "$1/channels/production.json" 2>/dev/null | tr -cd 0-9 | cut -c1-14)
  [ -z "$until" ] || [ "$(date -u +%Y%m%d%H%M%S)" -ge "$until" ]
}

# seed: put the image's rules in the home folder, unless it has better ones.
seed() {
  if [ -e "$rules/channels/production.json" ] && { ! expired "$rules" || expired "$image_rules"; }; then
    return 0
  fi
  mkdir -p "$rules" && cp -R "$image_rules/." "$rules/"
}

# fetch: get the current rules. In the background, so that a stop is not held up.
fetch() {
  timeout 30 trustabl rules pull --rules-source production >/dev/null 2>&1 &
  wait "$!" 2>/dev/null
}
trap 'exit 130' INT
trap 'exit 143' TERM

# The rules are good for 30 days. After that, get the current ones first.
if [ "$scan" != no ]; then
  if ! seed 2>/dev/null; then
    echo "discover: cannot write to $HOME, so the code scan has no detection rules. Mount a folder there that this user can write to." >&2
  elif [ "$scan" = yes ] && expired "$rules" && ! fetch; then
    echo "discover: the code scan's detection rules have expired, and the current ones could not be fetched. The scan uses the old ones." >&2
  fi
fi

exec discover "$@"
