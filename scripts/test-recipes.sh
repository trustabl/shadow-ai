#!/usr/bin/env bash
# Test the recipes in docs/recipes without a network or a CI system:
#   - the YAML recipes parse, and the GitHub ones pin each action by SHA
#   - their shell passes shellcheck, and so do the MDM scripts
#   - the versions and SHA-256 values agree across the recipes
#   - every recipe keeps the whole report folder, even when the scan fails
#   - scripts/pin-recipes.sh pins a copy of them to a release
#   - each CI recipe's shell, run with stand-ins for curl, gh, git, sudo,
#     apk and the two programs, stops at a wrong SHA-256 or attestation,
#     pulls the Analyzer's rules before the scan, and on a pull request
#     fetches the base and runs the gate, whose failure fails the job
#
# Usage: bash scripts/test-recipes.sh WORK
#   WORK  a folder that does not exist yet. The test runs inside it and
#         leaves it in place, so a failure can be looked at.
#
# Needs yq (v4), jq and shellcheck, which GitHub's Ubuntu runners have.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
recipes=$(cd "$here/../docs/recipes" && pwd)
checks=0
pass() { checks=$((checks + 1)); }
die() { echo "test-recipes: FAIL: $*" >&2; exit 1; }

[ $# -eq 1 ] || { echo "usage: bash scripts/test-recipes.sh WORK" >&2; exit 2; }
work=$1
case $work in /*) ;; *) die "WORK must be an absolute path" ;; esac
[ ! -e "$work" ] || die "WORK must not exist yet: $work"
for t in yq jq shellcheck sha256sum tar; do
  command -v "$t" >/dev/null || die "$t is needed"
done
mkdir -p "$work"

ci_files="gitlab/.gitlab-ci.yml azure-pipelines/azure-pipelines.yml bitbucket/bitbucket-pipelines.yml jenkins/Jenkinsfile"
gh_files="github/trustabl-discover.yml github/trustabl-discover-nightly.yml"
mdm_files=$(cd "$recipes" && find . -name '*.sh' -type f | sed 's|^\./||' | sort)
[ -n "$mdm_files" ] || die "no MDM script under $recipes"
ps_files=$(cd "$recipes" && find . -name '*.ps1' -type f | sed 's|^\./||' | sort)

# --- Parse and extract --------------------------------------------------

# extract ROOT OUT writes each recipe's YAML as JSON, and its shell as its
# CI runs it, under OUT.
extract() {
  local root=$1 out=$2 n i
  mkdir -p "$out"
  yq -o=json '.' "$root/github/trustabl-discover.yml" >"$out/gh-pr.json"
  yq -o=json '.' "$root/github/trustabl-discover-nightly.yml" >"$out/gh-nightly.json"
  yq -o=json '.' "$root/gitlab/.gitlab-ci.yml" >"$out/gitlab.json"
  yq -o=json '.' "$root/azure-pipelines/azure-pipelines.yml" >"$out/azure.json"
  yq -o=json '.' "$root/bitbucket/bitbucket-pipelines.yml" >"$out/bitbucket.json"
  for w in gh-pr gh-nightly; do
    n=$(jq '[.jobs[].steps[] | select(has("run"))] | length' "$out/$w.json")
    [ "$n" -eq 3 ] || die "$w: expected 3 run steps, found $n"
    for i in 0 1 2; do
      jq -r --argjson i "$i" '[.jobs[].steps[] | select(has("run"))][$i].run' "$out/$w.json" >"$out/$w-$i.sh"
    done
  done
  jq -r '.["trustabl-discover"].script | join("\n")' "$out/gitlab.json" >"$out/gitlab.sh"
  n=$(jq '[.steps[] | select(has("script"))] | length' "$out/azure.json")
  [ "$n" -eq 2 ] || die "azure: expected 2 script steps, found $n"
  for i in 0 1; do
    jq -r --argjson i "$i" '[.steps[] | select(has("script"))][$i].script' "$out/azure.json" >"$out/azure-$i.sh"
  done
  jq -r '.pipelines["pull-requests"]["**"][0].step.script | join("\n")' "$out/bitbucket.json" >"$out/bitbucket.sh"
  # The Jenkinsfile's sh ''' ... ''' block. Groovy does not expand $ in it.
  sed -n "/sh '''\$/,/^[[:space:]]*'''\$/p" "$root/jenkins/Jenkinsfile" | sed '1d;$d' >"$out/jenkins.sh"
  [ -s "$out/jenkins.sh" ] || die "jenkins: no sh ''' block"
}

extract "$recipes" "$work/shell"
pass

# --- Lint ----------------------------------------------------------------

bash "$here/check-action-pins.sh" "$recipes/github" || die "a GitHub recipe does not pin an action by SHA"
pass
# The CI recipes are linted at warning level: the analyzer step's v$V is
# left as the recipes show it.
shellcheck -S warning -s bash "$work/shell"/gh-*.sh "$work/shell"/azure-*.sh "$work/shell/bitbucket.sh" ||
  die "shellcheck: a CI recipe's bash"
shellcheck -S warning -s sh "$work/shell/gitlab.sh" "$work/shell/jenkins.sh" || die "shellcheck: a CI recipe's sh"
pass
for f in $mdm_files; do
  shellcheck "$recipes/$f" || die "shellcheck: $f"
  pass
done

# --- What the recipes promise --------------------------------------------

j() { jq -e "$2" "$work/shell/$1.json" >/dev/null || die "$1: expected $2"; pass; }
j gh-pr '.permissions == {"contents": "read", "security-events": "write", "actions": "read"}'
j gh-pr '[.jobs.discover.steps[] | select(.name == "Scan for agents")][0].env.BASE == "${{ github.event.pull_request.base.sha }}"'
j gh-pr '[.jobs.discover.steps[] | select(.name == "Upload SARIF to code scanning")][0] | .if == "${{ !cancelled() }}" and .["continue-on-error"] == true'
j gh-pr '[.jobs.discover.steps[] | select(.name == "Upload the report")][0] | .if == "${{ !cancelled() }}" and .with.path == "trustabl-discover-report/"'
j gh-nightly '.permissions == {"contents": "read"}'
j gh-nightly '[.jobs.discover.steps[] | select(has("run"))][2].env | keys == ["TRUSTABL_COLLECTOR_TOKEN", "TRUSTABL_GITHUB_APP_ID", "TRUSTABL_GITHUB_PRIVATE_KEY"]'
j gh-nightly '[.jobs.discover.steps[] | select(.name == "Keep the report for 7 days")][0] | .if == "${{ !cancelled() }}" and .with.path == "trustabl-discover-report/" and .with["retention-days"] == 7'
j gitlab '.["trustabl-discover"].artifacts == {"when": "always", "paths": ["trustabl-discover-report/"]}'
j azure '.steps[0] | .checkout == "self" and .persistCredentials == true'
j azure '[.steps[] | select(has("publish"))][0] | .publish == "trustabl-discover-report" and .condition == "succeededOrFailed()"'
j bitbucket '.pipelines["pull-requests"]["**"][0].step.artifacts.upload[0] | .paths == ["trustabl-discover-report/**"] and .["capture-on"] == "always"'
post=$(sed -n '/^  post {/,$p' "$recipes/jenkins/Jenkinsfile")
[[ $post == *"always {"*"archiveArtifacts artifacts: 'trustabl-discover-report/**'"* ]] ||
  die "jenkins: post always must archive the report folder"
pass
# The report folder stays where the scan writes it: no recipe sets --out.
if grep -rn -e '--out' -e '/tmp' "$recipes" --include='*.yml' --include='Jenkinsfile' --include='*.sh' \
  --include='*.ps1' --include='*.cmd'; then
  die "a recipe sets --out or uses /tmp"
fi
pass
# The macOS scripts differ only in the line that reads the token.
for f in $mdm_files; do
  grep -q '_darwin_all[.]tar[.]gz' "$recipes/$f" || continue
  diff <(grep -v '^TOKEN=' "$recipes/fleet/trustabl-discover.sh") <(grep -v '^TOKEN=' "$recipes/$f") ||
    die "$f differs from the Fleet script in more than its TOKEN line"
  pass
done

# --- The pins agree ------------------------------------------------------

# vals REGEX FILE...: every distinct first capture of REGEX in the files.
vals() {
  local re=$1; shift
  (cd "$recipes" && sed -nE "s~$re~\1~p" "$@") | sort -u
}
# one NAME VALUES: VALUES must be one value.
one() {
  [ -n "$2" ] && [ "$(printf '%s\n' "$2" | wc -l)" -eq 1 ] ||
    die "the recipes disagree on $1: $(printf '%s' "$2" | tr '\n' ' ')"
  pass
}
hex='^[0-9a-f]{64}$'
# shellcheck disable=SC2086 # the file lists split on purpose
{
  V=$(printf '%s\n%s\n' "$(vals '^[[:space:]]*-?[[:space:]]*V=([^[:space:]]+)$' $ci_files $mdm_files)" \
    "$(vals "^[[:space:]]*[$]V = '([^']+)'$" $ps_files)" | sed '/^$/d' | sort -u); one "Discover's V" "$V"
  S=$(vals '^[[:space:]]*-?[[:space:]]*S=([^[:space:]]+)$' $ci_files); one "S" "$S"
  AV=$(vals '^[[:space:]]*-?[[:space:]]*AV=([^[:space:]]+)$' $ci_files); one "AV" "$AV"
  AS=$(vals '^[[:space:]]*-?[[:space:]]*AS=([^[:space:]]+)$' $ci_files); one "AS" "$AS"
  [[ $S =~ $hex ]] && [[ $AS =~ $hex ]] || die "S and AS must be SHA-256 values"
  one "the GitHub Analyzer version" "$(printf '%s\n%s\n' "$AV" "$(vals '^[[:space:]]*V=([^[:space:]]+)$' $gh_files)" | sort -u)"
  one "the GitHub Analyzer SHA-256" "$(printf '%s\n%s\n' "$AS" "$(vals '^[[:space:]]*S=([^[:space:]]+)$' $gh_files)" | sort -u)"
  one "the Discover version" "$(printf '%s\n%s\n%s\n%s\n' "$V" \
    "$(vals '.*Install Trustabl Discover ([^ ]+).*' $gh_files azure-pipelines/azure-pipelines.yml)" \
    "$(vals '.*gh release download v([^ ]+) --repo trustabl/shadow-ai.*' $gh_files)" \
    "$(vals '.*trustabl-discover_([^_ $]+)_linux_amd64.*' $gh_files)" | sort -u)"
  one "the Azure Analyzer version" "$(printf '%s\n%s\n' "$AV" "$(vals '.*and the Analyzer ([^ ]+)$' azure-pipelines/azure-pipelines.yml)" | sort -u)"
}
for f in $mdm_files; do
  sha=$(vals '^SHA=([^[:space:]]+)$' "$f")
  [[ $sha =~ $hex ]] || die "$f: SHA= must be one SHA-256 value"
  pass
done
for f in $ps_files; do
  sha=$(vals "^[[:space:]]*[$]SHA = '([^']+)'$" "$f")
  [[ $sha =~ $hex ]] || die "$f: \$SHA must be one SHA-256 value"
  pass
done

# --- Stand-in releases ---------------------------------------------------

tv=9.8.7 # not the recipes' version, so pinning has to change it
rel=$work/release
mkdir -p "$rel" "$work/pkg/discover" "$work/pkg/analyzer"
cat >"$work/pkg/discover/trustabl-discover" <<'EOF'
#!/bin/sh
echo "trustabl-discover $*" >>"$CALLS"
mkdir -p trustabl-discover-report
echo '{}' >trustabl-discover-report/report.json
exit "${STUB_EXIT:-0}"
EOF
cat >"$work/pkg/analyzer/trustabl" <<'EOF'
#!/bin/sh
echo "trustabl $*" >>"$CALLS"
EOF
chmod 755 "$work/pkg/discover/trustabl-discover" "$work/pkg/analyzer/trustabl"
echo license >"$work/pkg/discover/LICENSE"
echo license >"$work/pkg/analyzer/LICENSE"
tar -czf "$rel/trustabl-discover_${tv}_linux_amd64.tar.gz" -C "$work/pkg/discover" trustabl-discover LICENSE
tar -czf "$rel/trustabl-discover_${tv}_darwin_all.tar.gz" -C "$work/pkg/discover" LICENSE trustabl-discover
echo 'only its checksum is used here' >"$rel/trustabl-discover_${tv}_windows_amd64.zip"
tar -czf "$rel/trustabl_${AV}_linux_amd64.tar.gz" -C "$work/pkg/analyzer" trustabl LICENSE
(cd "$rel" && sha256sum trustabl-discover_*) >"$work/checksums.txt"
dsum=$(sha256sum "$rel/trustabl-discover_${tv}_linux_amd64.tar.gz" | cut -d' ' -f1)
msum=$(sha256sum "$rel/trustabl-discover_${tv}_darwin_all.tar.gz" | cut -d' ' -f1)
wsum=$(sha256sum "$rel/trustabl-discover_${tv}_windows_amd64.zip" | cut -d' ' -f1)
asum=$(sha256sum "$rel/trustabl_${AV}_linux_amd64.tar.gz" | cut -d' ' -f1)
wrong=ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff

# --- Pinning -------------------------------------------------------------

cp -R "$recipes" "$work/pin-fail"
if bash "$here/pin-recipes.sh" 9.8 "$work/checksums.txt" "$work/pin-fail" >"$work/pin-fail.log" 2>&1; then
  die "pin-recipes took a version without three parts"
fi
pass
if bash "$here/pin-recipes.sh" 9.9.9 "$work/checksums.txt" "$work/pin-fail" >"$work/pin-fail.log" 2>&1; then
  die "pin-recipes pinned a version checksums.txt does not have"
fi
pass
cp -R "$recipes" "$work/pinned"
bash "$here/pin-recipes.sh" "$tv" "$work/checksums.txt" "$work/pinned" >"$work/pin.log" 2>&1 ||
  die "pin-recipes: $(cat "$work/pin.log")"
for f in $ci_files; do
  grep -Eq "^[[:space:]]*-?[[:space:]]*V=$tv\$" "$work/pinned/$f" &&
    grep -Eq "^[[:space:]]*-?[[:space:]]*S=$dsum\$" "$work/pinned/$f" || die "pin-recipes did not pin $f"
  pass
done
for f in $mdm_files; do
  grep -qx "V=$tv" "$work/pinned/$f" || die "pin-recipes did not pin $f's version"
  case $(grep -E '^[[:space:]]*A=' "$work/pinned/$f") in
    *darwin_all*) want=$msum ;;
    *linux_amd64*) want=$dsum ;;
    *) die "$f: an archive pin-recipes is not tested with" ;;
  esac
  grep -qx "SHA=$want" "$work/pinned/$f" || die "pin-recipes did not pin $f's SHA-256"
  pass
done
for f in $ps_files; do
  grep -Fqx "\$V = '$tv'" "$work/pinned/$f" && grep -Fqx "\$SHA = '$wsum'" "$work/pinned/$f" ||
    die "pin-recipes did not pin $f"
  pass
done
for f in $gh_files; do
  [ "$(grep -c "$tv" "$work/pinned/$f")" -eq 5 ] || die "pin-recipes did not pin $f"
  pass
done

# The stand-in Analyzer replaces the real one in the pinned copy.
extract "$work/pinned" "$work/sh-good"
for f in "$work/sh-good"/*.sh; do
  sed -i "s/$AS/$asum/g" "$f"
done
[ "$(cat "$work/sh-good"/*.sh | grep -c "$asum")" -eq 6 ] || die "the Analyzer SHA-256 is not in six places"
pass
mkdir -p "$work/sh-bad-discover" "$work/sh-bad-analyzer"
for f in "$work/sh-good"/*.sh; do
  sed "s/$dsum/$wrong/" "$f" >"$work/sh-bad-discover/${f##*/}"
  sed "s/$asum/$wrong/" "$f" >"$work/sh-bad-analyzer/${f##*/}"
done

# --- Stand-ins for the tools a CI image has ------------------------------

stubs=$work/stubs
mkdir -p "$stubs"
cat >"$stubs/curl" <<'EOF'
#!/bin/sh
# Serves the release downloads the recipes ask for from $RELEASES.
out= url=
while [ $# -gt 0 ]; do
  case $1 in
    -o) out=$2; shift 2 ;;
    -*) shift ;;
    *) url=$1; shift ;;
  esac
done
echo "curl $url" >>"$CALLS"
case $url in
  https://github.com/trustabl/shadow-ai/releases/download/v*/trustabl-discover_* | \
  https://github.com/trustabl/agent-reliability-analyzer/releases/download/v*/trustabl_*) ;;
  *) echo "curl stand-in: unexpected URL $url" >&2; exit 22 ;;
esac
tag=${url%/*}; tag=${tag##*/v}; name=${url##*/}
case $name in *_"$tag"_*) ;; *) echo "curl stand-in: $name is not version $tag" >&2; exit 22 ;; esac
[ -f "$RELEASES/$name" ] || { echo "curl: (22) The requested URL returned error: 404" >&2; exit 22; }
cp "$RELEASES/$name" "$out"
EOF
cat >"$stubs/gh" <<'EOF'
#!/bin/sh
echo "gh $*" >>"$CALLS"
case "$1 $2" in
  "release download")
    tag=$3; shift 3; repo= pattern=
    while [ $# -gt 0 ]; do
      case $1 in
        --repo) repo=$2; shift 2 ;;
        --pattern) pattern=$2; shift 2 ;;
        *) echo "gh stand-in: unexpected $1" >&2; exit 1 ;;
      esac
    done
    case $repo in trustabl/shadow-ai | trustabl/agent-reliability-analyzer) ;; *) echo "gh stand-in: repo $repo" >&2; exit 1 ;; esac
    case $pattern in *_"${tag#v}"_*) ;; *) echo "gh stand-in: $pattern is not $tag" >&2; exit 1 ;; esac
    [ -f "$RELEASES/$pattern" ] || { echo "release asset not found" >&2; exit 1; }
    cp "$RELEASES/$pattern" . ;;
  "attestation verify")
    case " $* " in *" --repo trustabl/shadow-ai "*) ;; *) echo "gh stand-in: no --repo" >&2; exit 1 ;; esac
    case " $* " in
      *" --signer-workflow trustabl/shadow-ai/.github/workflows/release.yml "*) ;;
      *) echo "gh stand-in: no --signer-workflow" >&2; exit 1 ;;
    esac
    exit "${ATTEST_EXIT:-0}" ;;
  *) echo "gh stand-in: unexpected command" >&2; exit 1 ;;
esac
EOF
printf '#!/bin/sh\necho "git $*" >>"$CALLS"\n' >"$stubs/git"
printf '#!/bin/sh\necho "apk $*" >>"$CALLS"\n' >"$stubs/apk"
cat >"$stubs/sudo" <<'EOF'
#!/usr/bin/env bash
# Only "sudo install FILE... /usr/local/bin/", into $FAKEBIN instead.
echo "sudo $*" >>"$CALLS"
[ "$1" = install ] || { echo "sudo stand-in: unexpected $1" >&2; exit 1; }
shift
args=("$@")
last=${args[${#args[@]}-1]}
[ "$last" = /usr/local/bin/ ] || { echo "sudo stand-in: unexpected target $last" >&2; exit 1; }
unset "args[${#args[@]}-1]"
exec install "${args[@]}" "$FAKEBIN/"
EOF
chmod 755 "$stubs"/*

# --- Running the recipes -------------------------------------------------

runs=0
# run_recipe RECIPE SHDIR [VAR=VALUE...] runs RECIPE's steps from SHDIR in a
# fresh case folder, as its CI would, and stops at the first step that
# fails. It sets case_dir and rc.
run_recipe() {
  local r=$1 shdir=$2 plan shell p dir
  shift 2
  runs=$((runs + 1))
  case_dir=$work/run/$runs-$r
  mkdir -p "$case_dir/checkout" "$case_dir/temp" "$case_dir/tmp" "$case_dir/bin"
  : >"$case_dir/calls"
  case $r in
    github-pr) plan="temp:gh-pr-0 temp:gh-pr-1 checkout:gh-pr-2"; shell="bash -e" ;;
    github-nightly) plan="temp:gh-nightly-0 temp:gh-nightly-1 checkout:gh-nightly-2"; shell="bash -e" ;;
    gitlab) plan="checkout:gitlab"; shell="sh -e" ;;
    azure) plan="checkout:azure-0 checkout:azure-1"; shell="bash --noprofile --norc" ;;
    bitbucket) plan="checkout:bitbucket"; shell="bash -e" ;;
    jenkins) plan="checkout:jenkins"; shell="sh -e" ;;
    *) die "no recipe $r" ;;
  esac
  rc=0
  for p in $plan; do
    dir=$case_dir/${p%%:*}
    # shellcheck disable=SC2086 # $shell is a command and its options
    (cd "$dir" && env -i PATH="$stubs:$case_dir/bin:/usr/bin:/bin" TMPDIR="$case_dir/tmp" \
      CALLS="$case_dir/calls" RELEASES="$rel" FAKEBIN="$case_dir/bin" "$@" \
      $shell "$shdir/${p#*:}.sh") >>"$case_dir/log" 2>&1 || rc=$?
    [ "$rc" -eq 0 ] || return 0
  done
}
called() { grep -Fxq -- "$1" "$case_dir/calls"; }
ran() { grep -Eq -- "^$1( |\$)" "$case_dir/calls"; }
show() { printf '%s\n--- calls:\n%s\n--- log:\n%s\n' "$1" "$(cat "$case_dir/calls")" "$(cat "$case_dir/log")"; }

base=3f9a7c15e0b2d84a6c91f3e7a5d0b82c14e6f973
for r in github-pr gitlab azure bitbucket jenkins; do
  case $r in
    github-pr) pr="BASE=$base"; ref=$base; at=$base ;;
    gitlab) pr="CI_MERGE_REQUEST_DIFF_BASE_SHA=$base"; ref=$base; at=$base ;;
    azure) pr="SYSTEM_PULLREQUEST_TARGETBRANCH=refs/heads/main"; ref=+main:base; at=base ;;
    bitbucket) pr="BITBUCKET_PR_DESTINATION_BRANCH=main"; ref=+main:base; at=base ;;
    jenkins) pr="CHANGE_TARGET=main"; ref=+main:base; at=base ;;
  esac

  # A pull request: install after the checks, pull the rules, fetch the
  # base and run the gate.
  run_recipe "$r" "$work/sh-good" GH_TOKEN=test "$pr"
  [ "$rc" -eq 0 ] || die "$(show "$r: a pull request that passes the gate exited $rc")"
  called "trustabl rules pull --rules-source production" || die "$(show "$r: no rules pull")"
  called "git fetch --no-tags --depth=1 origin $ref" || die "$(show "$r: the base was not fetched")"
  called "trustabl-discover --repo . --no-endpoint --fail-on high --base $at" || die "$(show "$r: no gate")"
  first_scan=$(grep -n -m 1 '^trustabl-discover ' "$case_dir/calls" | cut -d: -f1)
  first_rules=$(grep -n -m 1 '^trustabl rules pull' "$case_dir/calls" | cut -d: -f1)
  [ "$first_rules" -lt "$first_scan" ] || die "$(show "$r: the scan ran before the rules pull")"
  [ -f "$case_dir/checkout/trustabl-discover-report/report.json" ] || die "$r: the report is not in the checkout"
  pass

  # The default branch: no base and no gate.
  run_recipe "$r" "$work/sh-good" GH_TOKEN=test
  [ "$rc" -eq 0 ] || die "$(show "$r: a default branch run exited $rc")"
  called "trustabl-discover --repo . --no-endpoint" || die "$(show "$r: no scan")"
  if ran git; then die "$(show "$r: git ran on the default branch")"; fi
  pass

  # The gate fails the job with the scan's exit code.
  run_recipe "$r" "$work/sh-good" GH_TOKEN=test "$pr" STUB_EXIT=4
  [ "$rc" -eq 4 ] || die "$(show "$r: a gate that failed exited $rc, not 4")"
  pass

  # A wrong SHA-256 for the Analyzer stops it before either program runs.
  run_recipe "$r" "$work/sh-bad-analyzer" GH_TOKEN=test "$pr"
  [ "$rc" -ne 0 ] || die "$(show "$r: a wrong Analyzer SHA-256 passed")"
  if ran trustabl || ran trustabl-discover; then die "$(show "$r: a program ran after a wrong SHA-256")"; fi
  pass

  if [ "$r" = github-pr ]; then
    # An archive whose attestation fails is not installed.
    run_recipe "$r" "$work/sh-good" GH_TOKEN=test "$pr" ATTEST_EXIT=1
    [ "$rc" -ne 0 ] || die "$(show "$r: a failed attestation passed")"
    [ ! -e "$case_dir/bin/trustabl-discover" ] || die "$r: installed after a failed attestation"
    if ran trustabl-discover; then die "$(show "$r: the scan ran after a failed attestation")"; fi
  else
    # A wrong SHA-256 for Trustabl Discover stops it the same way.
    run_recipe "$r" "$work/sh-bad-discover" GH_TOKEN=test "$pr"
    [ "$rc" -ne 0 ] || die "$(show "$r: a wrong Discover SHA-256 passed")"
    if ran trustabl || ran trustabl-discover; then die "$(show "$r: a program ran after a wrong SHA-256")"; fi
  fi
  pass
done

# The nightly org scan.
run_recipe github-nightly "$work/sh-good" GH_TOKEN=test
[ "$rc" -eq 0 ] || die "$(show "github-nightly: exited $rc")"
called "trustabl rules pull --rules-source production" || die "$(show "github-nightly: no rules pull")"
called "trustabl-discover --org github:corp --no-endpoint --push https://console.corp.test" ||
  die "$(show "github-nightly: no org scan")"
pass

echo "test-recipes: $checks checks passed"
