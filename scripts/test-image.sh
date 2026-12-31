#!/usr/bin/env bash
# Check a built image the way people run it: its version, its user, scans of a
# mounted repo on a read-only file system, before and after its detection rules
# expire, and that it reads AWS with a role only. Needs Docker and git.
# Usage: test-image.sh IMAGE VERSION [PLATFORM]
set -euo pipefail

fail() { echo "test-image: $*" >&2; exit 1; }
[ $# -ge 2 ] || fail "usage: test-image.sh IMAGE VERSION [PLATFORM]"
image=$1
version=$2
platform=${3:-linux/amd64}

export MSYS_NO_PATHCONV=1 # Git Bash: leave the paths inside the container alone
work=$(mktemp -d)
if command -v cygpath >/dev/null 2>&1; then work=$(cygpath -m "$work"); fi
state="trustabl-discover-test-$$"
trap 'docker volume rm -f "$state" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT

# Locked down, as docs/docker.md shows it.
locked=(docker run --rm --platform "$platform" --read-only --cap-drop ALL
  --security-opt no-new-privileges --tmpfs /tmp)
me=(--user "$(id -u):$(id -g)")

# scan WANT DOCKER_ARGS...: run it and check the exit code.
scan() {
  local want=$1 got=0
  shift
  "${locked[@]}" "$@" >"$work/log" 2>&1 || got=$?
  [ "$got" -eq "$want" ] || fail "exit code $got, want $want: $(cat "$work/log")"
}
# listed REPORT: the report lists the sample repo's agent.
listed() {
  grep -Eq '"name": ?"Order helper"' "$1" || fail "the agent is not in $1: $(cat "$work/log")"
}

# Step 1: the version, and a user that is not root.
out=$("${locked[@]}" --tmpfs /state "$image" version)
[ "${out%%$'\n'*}" = "Trustabl Discover $version" ] || fail "version is '$out', want $version"
[ "$("${locked[@]}" --entrypoint id "$image" -u)" != 0 ] || fail "it runs as root"
echo "ok: $platform reports $version and does not run as root"

# A repo with one agent.
repo=$work/order-helper
mkdir "$repo" "$work/out"
cat > "$repo/agent.py" <<'PY'
from agents import Agent, function_tool


@function_tool
def lookup_order(order_id: str) -> str:
    """Look up an order."""
    return order_id


agent = Agent(name="Order helper", instructions="Help with orders.", tools=[lookup_order])
PY
echo 'openai-agents==0.3.0' > "$repo/requirements.txt"
git init -q "$repo"
git -C "$repo" remote add origin https://github.com/example-org/order-helper.git
git -C "$repo" add .
git -C "$repo" -c user.name=Test -c user.email=test@example.com commit -q -m "Add the order helper"

# Step 2: the image's own user reads a repo that belongs to someone else, with
# no network, and keeps its state and the report in a volume.
scan 0 --network none -v "$state:/state" -v "$repo:/repo:ro" "$image" --repo /repo --out /state/report
"${locked[@]}" -v "$state:/state" --entrypoint cat "$image" /state/report/report.json > "$work/out/volume.json"
listed "$work/out/volume.json"
echo "ok: it lists the agent of a mounted repo, with no network"

# Step 3: the owner of the repo gets the report in it. Twice, as the second run
# finds the report folder there.
for _ in 1 2; do
  scan 0 "${me[@]}" --network none --tmpfs /state -v "$repo:/work" "$image"
  listed "$repo/trustabl-discover-report/report.json"
  rm "$repo/trustabl-discover-report/report.json"
done
echo "ok: it writes the report into the mounted repo"

# Step 4: a repo cannot make git connect or start a program through its own git
# config. This one lacks an object, and its config names a list of bundles to
# download and a remote that is a program. A stand-in for the program git
# connects with leaves a mark. The repo is writable, or git would stop early:
# it makes a file there first. The scan goes on without the object, and says it
# read the repo in part.
bad=$work/bad
cp -R "$repo" "$bad"
tree=$(git -C "$bad" rev-parse 'HEAD^{tree}')
rm -f "$bad/.git/objects/${tree:0:2}/${tree:2}"
git -C "$bad" config core.repositoryformatversion 1
git -C "$bad" config extensions.partialClone other
git -C "$bad" config remote.other.promisor true
git -C "$bad" config remote.other.url 'ext::sh -c touch% /out/started'
git -C "$bad" config protocol.ext.allow always
git -C "$bad" config fetch.bundleURI http://127.0.0.1:9/list
# It reads what git sends first, or git can end on a closed pipe before it gets to
# the program.
printf '#!/bin/sh\n: > /out/connected\nread -r line\n' > "$work/remote-http"
chmod 755 "$work/remote-http"
hostile=("${me[@]}" --network none --tmpfs /state -v "$bad:/repo" -v "$work/out:/out"
  -v "$work/remote-http:/usr/libexec/git-core/git-remote-http:ro")
# Without the guard git does both, or this step would show nothing.
"${locked[@]}" "${hostile[@]}" --entrypoint /usr/bin/git "$image" -c safe.directory=/repo -C /repo \
  log -- agent.py >"$work/log" 2>&1 || true
for mark in connected started; do
  [ -e "$work/out/$mark" ] || fail "no \"$mark\" mark without the guard, so this step shows nothing: $(cat "$work/log")"
  rm "$work/out/$mark"
done
scan 5 "${hostile[@]}" "$image" --repo /repo --out /out/bad
listed "$work/out/bad/report.json"
for mark in connected started; do
  [ ! -e "$work/out/$mark" ] || fail "a repo's git config made git connect or start a program ($mark)"
done
echo "ok: a repo's git config cannot make git connect or start a program"

# Step 5: the rules in the image have expired. With no network the scan goes on
# with them and says so. With a network it gets the current ones first.
rules=/usr/share/trustabl/bundles/channels/production.json
"${locked[@]}" --entrypoint sed "$image" 's/"expires":"[^"]*"/"expires":"2020-01-01T00:00:00Z"/' "$rules" > "$work/expired.json"
grep -q 2020-01-01 "$work/expired.json" || fail "the rules hold no expiry date: $(cat "$work/expired.json")"
old=("${me[@]}" --tmpfs /state -v "$work/expired.json:$rules:ro" -v "$repo:/repo:ro" -v "$work/out:/out")
scan 5 --network none "${old[@]}" "$image" --repo /repo --out /out/old
listed "$work/out/old/report.json"
grep -q "rules have expired" "$work/log" || fail "no word about the expired rules: $(cat "$work/log")"
scan 0 "${old[@]}" "$image" --repo /repo --out /out/new
listed "$work/out/new/report.json"
echo "ok: it gets the current rules when its own have expired"

# Step 6: AWS is read with an IAM role only. Every key here is an example from
# AWS's own documentation. With none given, no command says a word of one.
key=AKIAIOSFODNN7EXAMPLE
secret=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
for args in "connect cloud-ecs" "connect bedrock-agentcore" connections doctor sources; do
  scan 0 --network none --tmpfs /state --tmpfs /work "$image" $args
  ! grep -Eiq 'access.?key|session.?token|profile|\.aws' "$work/log" || fail "\"$args\" names a key: $(cat "$work/log")"
  [ "${args#connect }" = "$args" ] || grep -q "takes no credential. It reads with the IAM role" "$work/log" ||
    fail "\"$args\" does not say what the source reads with: $(cat "$work/log")"
  [ "$args" != doctor ] || [ "$(grep -Ec '^(state folder|report folder|git|Trustabl Analyzer) +ok ' "$work/log")" = 4 ] ||
    fail "doctor misses something in the image: $(cat "$work/log")"
done

# A stand-in for AWS. It keeps what it is asked, gives a task its role and
# refuses everything else.
cat > "$work/aws" <<'SH'
#!/bin/sh
read -r request || exit 0
{
  echo "$request"
  while read -r header && [ "${#header}" -gt 1 ]; do echo "$header"; done
} >> /out/asked
status='403 Forbidden' body=
case $request in
  "GET /role "*)
    status='200 OK'
    body='{"AccessKeyId":"ASIAIOSFODNN7EXAMPLE","SecretAccessKey":"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY","Token":"example","Expiration":"2099-01-01T00:00:00Z"}'
    ;;
esac
printf 'HTTP/1.1 %s\r\nContent-Length: %s\r\nConnection: close\r\n\r\n%s' "$status" "${#body}" "$body"
SH
chmod 755 "$work/aws"
# ask FIRST DOCKER_RUN...: after the shell command FIRST, run both AWS sources
# beside the stand-in. The log gets what they print and their report, and
# out/asked what AWS was asked, when it was asked anything.
ask() {
  local first=$1
  shift
  rm -f "$work/out/asked"
  "$@" --network none -v "$work/aws:/aws:ro" -v "$work/out:/out" -e AWS_ENDPOINT_URL=http://127.0.0.1:8080 \
    -e TRUSTABL_CLOUD_ECS_REGIONS=us-east-1 -e TRUSTABL_BEDROCK_AGENTCORE_REGIONS=us-east-1 \
    --entrypoint sh "$image" -c "$first
      nc -ll -p 8080 -e /aws &
      sleep 1
      docker-entrypoint.sh --only cloud-ecs,bedrock-agentcore --out /tmp/report
      cat /tmp/report/report.json" >"$work/log" 2>&1 || true
}
in_image=("${locked[@]}" "${me[@]}" -e AWS_CONTAINER_CREDENTIALS_FULL_URI=http://127.0.0.1:8080/role)

# The role signs what AWS is asked.
ask : "${in_image[@]}" --tmpfs /state
grep -q "Credential=ASIAIOSFODNN7EXAMPLE/" "$work/out/asked" || fail "the role signed nothing: $(cat "$work/log")"

# refuses NAMES DOCKER_ARGS...: a run that is given a key names each of NAMES
# once, shows no value, and asks AWS for nothing, though there is a role.
refuses() {
  local names=$1 name
  shift
  ask : "${in_image[@]}" "$@"
  for name in $names; do
    [ "$(grep -oF "$name" "$work/log" | wc -l)" -eq 1 ] || fail "$name is not named once: $(cat "$work/log")"
  done
  grep -q "cannot be used: this image reads AWS with an IAM role only" "$work/log" || fail "it does not say why: $(cat "$work/log")"
  ! grep -qF -e "$key" -e "$secret" "$work/log" || fail "it shows a key it was given"
  [ ! -e "$work/out/asked" ] || fail "it asked AWS though a key was given: $(cat "$work/out/asked")"
}
refuses "AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN" --tmpfs /state \
  -e "AWS_ACCESS_KEY_ID=$key" -e "AWS_SECRET_ACCESS_KEY=$secret" -e AWS_SESSION_TOKEN=example
refuses "TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID TRUSTABL_CLOUD_ECS_SECRET_ACCESS_KEY TRUSTABL_CLOUD_ECS_SESSION_TOKEN
  TRUSTABL_BEDROCK_AGENTCORE_ACCESS_KEY_ID TRUSTABL_BEDROCK_AGENTCORE_SECRET_ACCESS_KEY TRUSTABL_BEDROCK_AGENTCORE_SESSION_TOKEN" \
  --tmpfs /state -e "TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID=$key" -e "TRUSTABL_BEDROCK_AGENTCORE_ACCESS_KEY_ID=$key" \
  -e "TRUSTABL_CLOUD_ECS_SECRET_ACCESS_KEY=$secret" -e "TRUSTABL_BEDROCK_AGENTCORE_SECRET_ACCESS_KEY=$secret" \
  -e TRUSTABL_CLOUD_ECS_SESSION_TOKEN=example -e TRUSTABL_BEDROCK_AGENTCORE_SESSION_TOKEN=example
mkdir -p "$work/home/.aws"
printf '[default]\naws_access_key_id = %s\naws_secret_access_key = %s\n' "$key" "$secret" > "$work/home/.aws/credentials"
refuses "~/.aws/credentials" -v "$work/home:/state"
mounted=(-v "$work/home/.aws/credentials:/keys:ro" -e AWS_SHARED_CREDENTIALS_FILE=/keys)
refuses AWS_SHARED_CREDENTIALS_FILE --tmpfs /state "${mounted[@]}"

# The same key signs once the image's own file is gone, or this step would show
# nothing. Only root can take that file away, in a container it can write to.
ask 'rm /usr/local/bin/discover.aws-roles-only || exit 1' \
  docker run --rm --platform "$platform" --user 0 "${mounted[@]}"
grep -q "Credential=$key/" "$work/out/asked" || fail "the key signed nothing without the image's file, so this step shows nothing: $(cat "$work/log")"
echo "ok: it reads AWS with a role, and names and uses no key"
