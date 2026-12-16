# Test the Intune recipe for Windows as Intune would run it, against a local
# release archive and a fake Console: place the token with the Win32 app's
# install command, run the platform script as an administrator, let the task
# it installs run as SYSTEM, and check what the task sent and left behind.
#
# Only for a throwaway machine such as a CI runner: it writes to Program
# Files and registers a scheduled task. It never deletes WORK.
#
# Usage: test-mdm-windows.ps1 RECIPES BINARY WORK
#   RECIPES  docs/recipes/intune
#   BINARY   trustabl-discover.exe, built at the script's version
#   WORK     a folder that does not exist yet
param(
  [Parameter(Mandatory = $true)] [string] $Recipes,
  [Parameter(Mandatory = $true)] [string] $Binary,
  [Parameter(Mandatory = $true)] [string] $Work
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2

$script:Checks = 0
function Add-Pass { $script:Checks++ }
function Exit-Test([string] $Why) { throw "test-mdm-windows: $Why" }

$Platform = Join-Path $Recipes 'trustabl-discover-windows.ps1'
$Install = Join-Path $Recipes 'collector-token-install.cmd'
$Dir = Join-Path $env:ProgramW6432 'Trustabl Discover'
$TaskName = 'Trustabl Discover'
if (Test-Path -LiteralPath $Work) { Exit-Test "$Work already exists" }
if (Test-Path -LiteralPath $Dir) { Exit-Test "$Dir already exists: run this on a throwaway machine" }
New-Item -ItemType Directory -Path $Work | Out-Null
$Work = (Resolve-Path -LiteralPath $Work).Path

$Text = Get-Content -Raw -LiteralPath $Platform
$V = [regex]::Match($Text, "(?m)^\`$V = '([^']+)'").Groups[1].Value
if (-not $V) { Exit-Test "$Platform has no `$V line" }
$Have = (& $Binary version | Select-Object -First 1) -replace '^Trustabl Discover ', ''
if ($Have -ne $V) { Exit-Test "the binary is version '$Have'; the script wants $V" }

# The release: the program in a zip named as the release names it.
$Rel = Join-Path $Work "release\v$V"
New-Item -ItemType Directory -Path $Rel, "$Work\zip", "$Work\pkg" | Out-Null
Copy-Item -LiteralPath $Binary -Destination "$Work\zip\trustabl-discover.exe"
Set-Content -LiteralPath "$Work\zip\LICENSE" -Value 'license'
$Zip = Join-Path $Rel "trustabl-discover_${V}_windows_amd64.zip"
Compress-Archive -Path "$Work\zip\*" -DestinationPath $Zip
$Sha = (Get-FileHash -Algorithm SHA256 -LiteralPath $Zip).Hash.ToLowerInvariant()

# A fake Console that answers a push as the Console does and records, for each
# request, its path, whether the token was right and how many observations it
# held.
$Token = 'test-token-' + [guid]::NewGuid().ToString('N')
Set-Content -LiteralPath "$Work\console.py" -Encoding ASCII -Value @'
import http.server
import json
import os
import sys

port_file, log_file = sys.argv[1:3]
token = os.environ["CONSOLE_TOKEN"]


class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        rec = {"path": self.path,
               "auth_ok": self.headers.get("Authorization") == "Bearer " + token}
        try:
            rec["observations"] = len(json.loads(body)["observations"])
        except Exception:
            rec["observations"] = None
        with open(log_file, "a") as f:
            f.write(json.dumps(rec) + "\n")
        if not rec["auth_ok"]:
            self.answer(401, {"error": "unauthorized"})
        elif rec["observations"] is None:
            self.answer(400, {"error": "bad request"})
        else:
            self.answer(200, {"stored": rec["observations"], "updated": 0,
                              "duplicates": 0, "agents_created": 0, "refused": []})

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
with open(port_file, "w") as f:
    f.write(str(server.server_port))
server.serve_forever()
'@
$env:CONSOLE_TOKEN = $Token
$Console = Start-Process -FilePath python -PassThru -NoNewWindow `
  -ArgumentList "`"$Work\console.py`"", "`"$Work\port`"", "`"$Work\console.log`""
Remove-Item -LiteralPath Env:\CONSOLE_TOKEN

# Write-Platform SHA writes the copy of the platform script that reaches only
# this folder and the fake Console.
function Write-Platform([string] $Hash) {
  $port = (Get-Content -Raw -LiteralPath "$Work\port").Trim()
  $copy = [regex]::Replace($Text, "(?m)^\`$SHA = '[0-9a-f]{64}'", "`$SHA = '$Hash'")
  $copy = $copy.Replace('https://github.com/trustabl/shadow-ai/releases/download', 'file:///' + ($Work -replace '\\', '/') + '/release')
  $copy = $copy.Replace('https://console.corp.test', "http://127.0.0.1:$port")
  if (-not $copy.Contains("`$SHA = '$Hash'")) { Exit-Test 'the copy SHA-256 line was not replaced' }
  if ($copy.Contains('https://')) { Exit-Test 'the copy still reaches the network' }
  Set-Content -LiteralPath "$Work\platform.ps1" -Encoding UTF8 -Value $copy
}

# Invoke-Platform runs the copy as Intune would, and returns when the run of
# the task it starts has ended, with that run's exit code.
function Invoke-Platform {
  $since = Get-Date
  & powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$Work\platform.ps1" | Out-Host
  if ($LASTEXITCODE -ne 0) { Exit-Test "the platform script exited $LASTEXITCODE" }
  return Wait-Task $since
}
# Invoke-Task starts the task again, as its daily trigger would.
function Invoke-Task {
  Start-Sleep -Seconds 1
  $since = Get-Date
  Start-ScheduledTask -TaskName $TaskName
  return Wait-Task $since
}
function Wait-Task([datetime] $Since) {
  for ($i = 0; $i -lt 360; $i++) {
    Start-Sleep -Milliseconds 500
    $task = Get-ScheduledTask -TaskName $TaskName
    $info = $task | Get-ScheduledTaskInfo
    # 267009: running; 267011: not run yet.
    if ($task.State -ne 'Running' -and $info.LastRunTime -ge $Since.AddSeconds(-1) -and
      $info.LastTaskResult -ne 267009 -and $info.LastTaskResult -ne 267011) {
      return $info.LastTaskResult
    }
  }
  Exit-Test 'the task did not end within three minutes'
}
# Show-Run runs the daily script as this administrator, to show why it failed.
function Show-Run {
  & powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$Dir\daily.ps1" 2>&1 |
    Out-String | Write-Output
}
# Get-Request lists the requests the fake Console got; wrap it in @().
function Get-Request {
  if (Test-Path -LiteralPath "$Work\console.log") {
    Get-Content -LiteralPath "$Work\console.log" | ForEach-Object { $_ | ConvertFrom-Json }
  }
}
function Get-Left { return ((Get-ChildItem -LiteralPath $Dir -Force | ForEach-Object { $_.Name } | Sort-Object) -join ' ') }
function Get-Holder([string] $Path) {
  $sids = (Get-Acl -LiteralPath $Path).Access | ForEach-Object {
    $_.IdentityReference.Translate([System.Security.Principal.SecurityIdentifier]).Value
  }
  return ((@($sids) | Sort-Object -Unique) -join ' ')
}
$Holders = 'S-1-5-18 S-1-5-32-544'

try {
  for ($i = 0; -not (Test-Path -LiteralPath "$Work\port"); $i++) {
    if ($i -ge 100) { Exit-Test 'the fake Console did not start' }
    Start-Sleep -Milliseconds 100
  }

  # The Win32 app places the token. Intune runs its install command as SYSTEM.
  Set-Content -LiteralPath "$Work\pkg\collector-token" -Encoding ASCII -Value $Token
  Copy-Item -LiteralPath $Install -Destination "$Work\pkg\collector-token-install.cmd"
  & cmd.exe /d /c "$Work\pkg\collector-token-install.cmd"
  if ($LASTEXITCODE -ne 0) { Exit-Test "the token install command exited $LASTEXITCODE" }
  if ((Get-Holder "$Dir\collector-token") -ne $Holders) { Exit-Test 'others can open the token' }
  Add-Pass

  # First run: install, scan, send.
  Write-Platform $Sha
  $rc = Invoke-Platform
  if ($rc -ne 0) { Show-Run; Exit-Test "first run: the task exited $rc" }
  $req = @(Get-Request)
  if ($req.Count -ne 1 -or -not $req[0].auth_ok -or $req[0].path -ne '/api/collect/inventory/observations' -or
    -not ($req[0].observations -gt 0)) {
    Exit-Test "first run: the Console got $(Get-Content -Raw -LiteralPath "$Work\console.log")"
  }
  Add-Pass
  $left = Get-Left
  if ($left -ne 'collector-token daily.ps1 last-attempt trustabl-discover.exe') { Exit-Test "first run left: $left" }
  Add-Pass
  if ((Get-FileHash -LiteralPath "$Dir\trustabl-discover.exe").Hash -ne (Get-FileHash -LiteralPath $Binary).Hash) {
    Exit-Test 'first run: the program is not the one in the archive'
  }
  Add-Pass
  if (-not (Get-Acl -LiteralPath $Dir).AreAccessRulesProtected) { Exit-Test 'the folder inherits rules' }
  foreach ($p in $Dir, "$Dir\collector-token", "$Dir\daily.ps1", "$Dir\trustabl-discover.exe", "$Dir\last-attempt") {
    $h = Get-Holder $p
    if ($h -ne $Holders) { Exit-Test "$p can be opened by $h" }
  }
  Add-Pass
  $task = Get-ScheduledTask -TaskName $TaskName
  if ($task.Principal.UserId -notmatch '(^|\\)SYSTEM$') { Exit-Test "the task runs as $($task.Principal.UserId)" }
  if ($task.Settings.DisallowStartIfOnBatteries -or $task.Settings.StopIfGoingOnBatteries -or
    -not $task.Settings.StartWhenAvailable) {
    Exit-Test 'the task does not run on battery, or skips a missed day'
  }
  if (@($task.Triggers).Count -ne 1 -or $task.Triggers[0].DaysInterval -ne 1) { Exit-Test 'the task is not daily' }
  Add-Pass
  foreach ($p in "$Dir\daily.ps1", "$Dir\last-attempt", "$Work\platform.ps1", "$Work\console.log") {
    if ((Get-Content -Raw -LiteralPath $p).Contains($Token)) { Exit-Test "$p holds the token" }
  }
  Add-Pass
  Copy-Item -LiteralPath "$Dir\daily.ps1" -Destination "$Work\daily.ps1"

  # Same version: nothing to download, so it runs with the release gone.
  Rename-Item -LiteralPath "$Work\release" -NewName 'release-gone'
  $rc = Invoke-Task
  Rename-Item -LiteralPath "$Work\release-gone" -NewName 'release'
  if ($rc -ne 0) { Show-Run; Exit-Test "same version: the task exited $rc" }
  if (@(Get-Request).Count -ne 2) { Exit-Test 'same version: the report was not sent' }
  $left = Get-Left
  if ($left -ne 'collector-token daily.ps1 last-attempt trustabl-discover.exe') { Exit-Test "same version left: $left" }
  Add-Pass

  # No token: it scans, then stops before the marker and the push.
  $marker = (Get-Item -LiteralPath "$Dir\last-attempt").LastWriteTimeUtc
  Move-Item -LiteralPath "$Dir\collector-token" -Destination "$Work\collector-token.moved"
  $rc = Invoke-Task
  if ($rc -eq 0) { Exit-Test 'no token: the task succeeded' }
  if (@(Get-Request).Count -ne 2) { Exit-Test 'no token: something was sent' }
  if ((Get-Item -LiteralPath "$Dir\last-attempt").LastWriteTimeUtc -ne $marker) { Exit-Test 'no token: the marker moved' }
  $left = Get-Left
  if ($left -ne 'daily.ps1 last-attempt trustabl-discover.exe') { Exit-Test "no token left: $left" }
  Move-Item -LiteralPath "$Work\collector-token.moved" -Destination "$Dir\collector-token"
  Add-Pass

  # A wrong SHA-256: the archive is refused and nothing is installed or sent.
  Remove-Item -LiteralPath "$Dir\trustabl-discover.exe"
  Write-Platform ('f' * 64)
  $rc = Invoke-Platform
  if ($rc -eq 0) { Exit-Test 'wrong SHA-256: the task succeeded' }
  if (@(Get-Request).Count -ne 2) { Exit-Test 'wrong SHA-256: something was sent' }
  $left = Get-Left
  if ($left -ne 'collector-token daily.ps1 last-attempt') { Exit-Test "wrong SHA-256 left: $left" }
  Add-Pass
} finally {
  if (-not $Console.HasExited) { Stop-Process -Id $Console.Id -Force }
  Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
}
Write-Output "test-mdm-windows: $($script:Checks) checks passed"
