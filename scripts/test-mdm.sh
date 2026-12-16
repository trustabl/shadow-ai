#!/usr/bin/env bash
# Run an MDM recipe script as root, as the MDM would, against a local
# release archive and a fake Console, and check that:
#   - a wrong SHA-256 stops it before anything is installed or sent
#   - it installs or updates only when the version line differs, and the
#     program it installs belongs to root
#   - it leaves only the program and the attempt marker in its folder, and
#     nothing in the temporary folder
#   - the report it sends is a file only root can read, and is removed
#   - exit code 5 still sends what was read, exit code 3 sends nothing, and
#     a refused push exits 6 with the attempt marked
#   - with no token it stops before marking an attempt
#   - its output never shows the Console token
#
# Usage: sudo bash scripts/test-mdm.sh SCRIPT BINARY WORK
#   SCRIPT  an MDM script under docs/recipes
#   BINARY  trustabl-discover built for this machine; its version line must
#           name the script's V
#   WORK    a folder that does not exist yet. The test runs inside it and
#           leaves it in place, so a failure can be looked at.
#
# The script runs from a copy whose install folder, download address,
# SHA-256, token file and Console address point into WORK: nothing is
# downloaded and nothing leaves this machine. The scans are real scans of
# this machine. Their reports go only to the fake Console, which keeps no
# report, and the script removes them.
set -euo pipefail

checks=0
pass() { checks=$((checks + 1)); }
die() { echo "test-mdm: FAIL: $*" >&2; exit 1; }

[ $# -eq 3 ] || { echo "usage: sudo bash scripts/test-mdm.sh SCRIPT BINARY WORK" >&2; exit 2; }
script=$1
binary=$2
work=$3
[ "$(id -u)" -eq 0 ] || die "run as root: the MDM runs the script as root"
[ -f "$script" ] || die "no script: $script"
[ -x "$binary" ] || die "no binary: $binary"
case $work in
  /*) ;;
  *) die "WORK must be an absolute path" ;;
esac
case $work in
  *[!A-Za-z0-9/._-]*) die "WORK may hold only letters, digits, / . _ and -: $work" ;;
esac
[ ! -e "$work" ] || die "WORK must not exist yet: $work"
command -v python3 >/dev/null || die "python3 is needed for the fake Console"

V=$(sed -n 's/^V=//p' "$script")
[ -n "$V" ] || die "$script has no V= line"
have=$("$binary" version | sed -n '1s/^Trustabl Discover //p')
[ "$have" = "$V" ] || die "the binary is version '$have'; the script wants $V"

if grep -q 'FLEET_SECRET_TRUSTABL_COLLECTOR_TOKEN' "$script"; then
  token_from=fleet
elif grep -q 'collector-token' "$script"; then
  token_from=file
else
  die "$script reads its token from neither a Fleet secret nor a token file"
fi

umask 077
mkdir -p "$work/release/v$V" "$work/pkg" "$work/cases"

sha256_of() {
  if command -v sha256sum >/dev/null; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

# A release archive, owned by a build user rather than root, as goreleaser's
# are, under every name a script may download.
cp "$binary" "$work/pkg/trustabl-discover"
chmod 755 "$work/pkg/trustabl-discover"
echo license >"$work/pkg/LICENSE"
tar_version=$(tar --version 2>/dev/null || true)
case $tar_version in
  *"GNU tar"*) tar -czf "$work/archive.tar.gz" --owner=+1001 --group=+1001 -C "$work/pkg" trustabl-discover LICENSE ;;
  *) tar -czf "$work/archive.tar.gz" --uid 1001 --gid 1001 -C "$work/pkg" trustabl-discover LICENSE ;;
esac
listed=$(tar -tvzf "$work/archive.tar.gz")
case $listed in
  *1001*) ;;
  *) die "the test archive is not owned by uid 1001: $listed" ;;
esac
for p in darwin_all linux_amd64 linux_arm64; do
  cp "$work/archive.tar.gz" "$work/release/v$V/trustabl-discover_${V}_$p.tar.gz"
done
sum=$(sha256_of "$work/archive.tar.gz")
wrong=ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff
token=test-token-$(od -An -tx1 -N12 /dev/urandom | tr -d ' \n')

cat >"$work/console.py" <<'EOF'
# A fake Console: it answers a push as the Console does, and records for
# each request whether the token was right and who could read the report
# file at that moment. It keeps no report.
import http.server
import json
import os
import stat
import sys

port_file, log_file, report, mode = sys.argv[1:5]
token = os.environ["CONSOLE_TOKEN"]
PATH = "/api/collect/inventory/observations"


class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        rec = {"path": self.path,
               "auth_ok": self.headers.get("Authorization") == "Bearer " + token}
        try:
            st = os.stat(report)
            rec["report_mode"] = "%o" % stat.S_IMODE(st.st_mode)
            rec["report_uid"] = st.st_uid
        except OSError:
            rec["report_mode"] = None
            rec["report_uid"] = None
        try:
            rec["observations"] = len(json.loads(body)["observations"])
        except Exception:
            rec["observations"] = None
        with open(log_file, "a") as f:
            f.write(json.dumps(rec) + "\n")
        if mode == "refuse" or not rec["auth_ok"]:
            self.answer(401, {"error": "unauthorized"})
        elif rec["path"] != PATH or rec["observations"] is None:
            self.answer(400, {"error": "bad request"})
        else:
            n = rec["observations"]
            self.answer(200, {"stored": n, "updated": 0, "duplicates": 0,
                              "agents_created": 0, "refused": []})

    def answer(self, code, obj):
        data = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass


server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
with open(port_file + ".new", "w") as f:
    f.write(str(server.server_address[1]))
os.rename(port_file + ".new", port_file)
server.serve_forever()
EOF

console_pid=
stop_console() {
  if [ -n "$console_pid" ]; then
    kill "$console_pid" 2>/dev/null || true
    wait "$console_pid" 2>/dev/null || true
    console_pid=
  fi
}
trap stop_console EXIT

# new_case NAME CONSOLE [RELEASE [SHA]] makes a case folder with a fake
# Console (CONSOLE is ok or refuse) and a copy of the script that installs
# into the case folder, downloads from RELEASE ($work/release by default),
# checks SHA (the archive's by default) and sends to the fake Console.
new_case() {
  name=$1
  local console=$2 release=${3:-$work/release} sha=${4:-$sum} i=0
  case_dir=$work/cases/$name
  dir="$case_dir/Trustabl Discover"
  mkdir -p "$case_dir/tmp"
  CONSOLE_TOKEN=$token python3 "$work/console.py" "$case_dir/port" "$case_dir/console.log" \
    "$dir/report.json" "$console" &
  console_pid=$!
  while [ ! -s "$case_dir/port" ]; do
    i=$((i + 1))
    [ "$i" -le 100 ] || die "$name: the fake Console did not start"
    sleep 0.1
  done
  sed -e "s|^DIR=.*|DIR=\"$dir\"|" \
    -e "s|^SHA=.*|SHA=$sha|" \
    -e "s|https://github.com/trustabl/shadow-ai/releases/download|file://$release|" \
    -e "s|https://console.corp.test|http://127.0.0.1:$(cat "$case_dir/port")|" \
    -e "s|/Library/Trustabl/collector-token|$case_dir/collector-token|g" \
    -e "s|/etc/trustabl/collector-token|$case_dir/collector-token|g" \
    "$script" >"$case_dir/script.sh"
  # The copy must reach nothing outside the case folder.
  grep -qxF "DIR=\"$dir\"" "$case_dir/script.sh" || die "$name: the copy's DIR= line was not replaced"
  if grep -vF "$work" "$case_dir/script.sh" | grep -n -e 'https://' -e '/Library/' -e '/etc/' -e '/opt/' -e '/var/'; then
    die "$name: the copy still points outside $case_dir"
  fi
}

# run_script [token] runs the copy as an MDM would: as root, from /, with
# a bare environment and, given "token", the Console token. Fleet writes a
# secret's value into the script it sends; Jamf and Intune read the file.
run_script() {
  local run="$case_dir/script.sh"
  if [ "${1:-}" = token ]; then
    if [ "$token_from" = fleet ]; then
      run="$case_dir/script-sent.sh"
      sed 's|[$]FLEET_SECRET_TRUSTABL_COLLECTOR_TOKEN|'"$token"'|g' "$case_dir/script.sh" >"$run"
      grep -qF -- "$token" "$run" || die "$name: the token was not written into the script"
    else
      printf '%s\n' "$token" >"$case_dir/collector-token"
    fi
  fi
  rc=0
  (cd / && env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LANG=C TMPDIR="$case_dir/tmp" \
    /bin/sh "$run") >"$case_dir/log" 2>&1 || rc=$?
  stop_console
}

show() { printf '%s\n--- output:\n%s\n' "$1" "$(cat "$case_dir/log")"; }
left() { (cd "$dir" 2>/dev/null && ls -A) | tr '\n' ' '; }
owner_mode() { stat -c '%u %a' "$1" 2>/dev/null || stat -f '%u %Lp' "$1"; }
requests() { if [ -f "$case_dir/console.log" ]; then echo $(($(wc -l <"$case_dir/console.log"))); else echo 0; fi; }

# The checks every case makes.
common() {
  [ ! -e "$dir/report.json" ] || die "$(show "$name: the report was left behind")"
  [ -z "$(ls -A "$case_dir/tmp")" ] || die "$(show "$name: the temporary folder was left behind")"
  if grep -qF -- "$token" "$case_dir/log"; then die "$name: the output shows the token"; fi
  pass
}
# expect_left FILES checks what the script's folder holds.
expect_left() {
  [ "$(left)" = "$1" ] || die "$(show "$name: the folder holds '$(left)', not '$1'")"
  pass
}
# expect_sent checks that the report reached the Console with the token,
# from a file only root could read.
expect_sent() {
  local n good
  n=$(requests)
  good=$(grep -cE '^\{"path": "/api/collect/inventory/observations", "auth_ok": true, "report_mode": "600", "report_uid": 0, "observations": [0-9]+\}$' "$case_dir/console.log" || true)
  [ "$n" -ge 1 ] && [ "$good" -eq "$n" ] ||
    die "$(show "$name: the Console saw $n requests, $good as expected: $(cat "$case_dir/console.log" 2>/dev/null)")"
  pass
}
expect_unsent() {
  [ "$(requests)" -eq 0 ] || die "$(show "$name: a report was sent")"
  pass
}

# A wrong SHA-256 stops it before anything is installed or sent.
new_case wrong-sha ok "$work/release" "$wrong"
run_script token
[ "$rc" -ne 0 ] || die "$(show "$name: a wrong SHA-256 passed")"
expect_left ""
expect_unsent
common

# The first run installs the program, scans and sends.
new_case first-run ok
run_script token
[ "$rc" -eq 0 ] || die "$(show "$name: exited $rc")"
expect_left "last-attempt trustabl-discover "
[ "$(owner_mode "$dir/trustabl-discover")" = "0 755" ] ||
  die "$name: the program is $(owner_mode "$dir/trustabl-discover") (uid, mode), not root's 755"
[ "$(owner_mode "$dir")" = "0 700" ] || die "$name: the folder is $(owner_mode "$dir") (uid, mode), not root's 700"
cmp -s "$dir/trustabl-discover" "$binary" || die "$name: the program installed is not the archive's"
expect_sent
common

# The same version: nothing is downloaded. The copy downloads from a
# folder that does not exist, so a download would fail the run.
new_case same-version ok "$work/no-release"
mkdir -p "$dir"
cp "$binary" "$dir/trustabl-discover"
run_script token
[ "$rc" -eq 0 ] || die "$(show "$name: exited $rc")"
cmp -s "$dir/trustabl-discover" "$binary" || die "$name: the program was replaced"
expect_left "last-attempt trustabl-discover "
expect_sent
common

# Another version: the program is replaced.
new_case update ok
mkdir -p "$dir"
printf '#!/bin/sh\necho "Trustabl Discover 0.0.1"\n' >"$dir/trustabl-discover"
chmod 755 "$dir/trustabl-discover"
run_script token
[ "$rc" -eq 0 ] || die "$(show "$name: exited $rc")"
cmp -s "$dir/trustabl-discover" "$binary" || die "$name: the program was not replaced"
expect_left "last-attempt trustabl-discover "
expect_sent
common

# A refused push exits 6, with the attempt marked.
new_case refused refuse
run_script token
[ "$rc" -eq 6 ] || die "$(show "$name: exited $rc, not 6")"
expect_left "last-attempt trustabl-discover "
common

# wrapper EXIT_CODE installs a program of the script's version whose scan
# is the real one but ends with EXIT_CODE; 3 means it read nothing.
wrapper() {
  mkdir -p "$dir"
  {
    echo '#!/bin/sh'
    echo 'case $1 in'
    echo "  version) echo \"Trustabl Discover $V\" ;;"
    if [ "$1" -eq 3 ]; then
      echo '  endpoint) exit 3 ;;'
    else
      echo "  endpoint) shift; \"$work/pkg/trustabl-discover\" endpoint \"\$@\"; exit $1 ;;"
    fi
    echo "  *) exec \"$work/pkg/trustabl-discover\" \"\$@\" ;;"
    echo 'esac'
  } >"$dir/trustabl-discover"
  chmod 755 "$dir/trustabl-discover"
}

# Exit code 5, part of the machine not read: what was read is sent.
new_case partial ok
wrapper 5
run_script token
[ "$rc" -eq 0 ] || die "$(show "$name: exited $rc")"
expect_left "last-attempt trustabl-discover "
expect_sent
common

# Exit code 3, nothing read: nothing is sent and no attempt is marked.
new_case unreadable ok
wrapper 3
run_script token
[ "$rc" -eq 3 ] || die "$(show "$name: exited $rc, not 3")"
expect_left "trustabl-discover "
expect_unsent
common

# No token: it stops before marking an attempt. Fleet refuses a script whose
# custom variable is missing, so the Fleet script never runs without its
# token; run it so anyway, but leave its exit code unchecked: macOS's /bin/sh,
# bash 3.2, exits 0 after an unbound variable when -e and an EXIT trap are set.
new_case no-token ok
run_script
if [ "$token_from" = file ]; then
  [ "$rc" -ne 0 ] || die "$(show "$name: ran without a token")"
fi
expect_left "trustabl-discover "
expect_unsent
common

echo "test-mdm: $checks checks passed for $script"
