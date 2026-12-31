# Trustabl Discover for Intune on Windows. Intune runs a platform script only
# once, so this one installs a task that scans the machine as SYSTEM every day
# and sends the report to the Console. The token is never printed.
$ErrorActionPreference = 'Stop'

$Dir = Join-Path $env:ProgramW6432 'Trustabl Discover'
$Job = Join-Path $Dir 'daily.ps1'
New-Item -ItemType Directory -Force -Path $Dir | Out-Null

# Only SYSTEM and Administrators can open the folder, and with it the token,
# the report, and the program and script the task runs.
$Acl = New-Object System.Security.AccessControl.DirectorySecurity
$Acl.SetAccessRuleProtection($true, $false)
foreach ($Sid in 'S-1-5-18', 'S-1-5-32-544') {
  $Id = New-Object System.Security.Principal.SecurityIdentifier -ArgumentList $Sid
  $Acl.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule -ArgumentList `
        $Id, 'FullControl', 'ContainerInherit, ObjectInherit', 'None', 'Allow'))
}
Set-Acl -LiteralPath $Dir -AclObject $Acl

Set-Content -LiteralPath $Job -Encoding UTF8 -Value @'
$ErrorActionPreference = 'Stop'

# The archive's SHA-256 sits beside V. Change both together.
$V = '1.0.0-alpha.2'
$SHA = '6b75e44f818c8abeb8ffa717677581127a69ba4b502a293e94a13304483624b1'
$Dir = Join-Path $env:ProgramW6432 'Trustabl Discover'
$Bin = Join-Path $Dir 'trustabl-discover.exe'
$Report = Join-Path $Dir 'report.json'
$Work = Join-Path $Dir 'work'

try {
  try {
    $Have = (& $Bin version | Select-Object -First 1) -replace '^Trustabl Discover ', ''
  } catch {
    $Have = ''
  }
  if ($Have -ne $V) {
    New-Item -ItemType Directory -Force -Path $Work | Out-Null
    $A = "trustabl-discover_${V}_windows_amd64.zip"
    curl.exe -fsSL -o "$Work\$A" "https://github.com/trustabl/shadow-ai/releases/download/v$V/$A"
    if ($LASTEXITCODE -ne 0) { throw "The download of $A failed." }
    if ((Get-FileHash -Algorithm SHA256 -LiteralPath "$Work\$A").Hash -ne $SHA) {
      throw "$A does not match the SHA-256 beside V."
    }
    Expand-Archive -LiteralPath "$Work\$A" -DestinationPath "$Work\x"
    Copy-Item -LiteralPath "$Work\x\trustabl-discover.exe" -Destination $Bin -Force
  }

  # Exit code 5: part of the machine was not read. Send what was read.
  $Scan = Start-Process -FilePath $Bin -NoNewWindow -Wait -PassThru -RedirectStandardOutput $Report `
    -ArgumentList 'endpoint', '--person-domain', 'corp.test', '--interval-seconds', '86400'
  if ($Scan.ExitCode -ne 0 -and $Scan.ExitCode -ne 5) { exit $Scan.ExitCode }

  $env:TRUSTABL_COLLECTOR_TOKEN = (Get-Content -Raw -LiteralPath (Join-Path $Dir 'collector-token')).Trim()
  Set-Content -LiteralPath (Join-Path $Dir 'last-attempt') -Value (Get-Date -Format o)
  & $Bin push $Report --to https://console.corp.test
  exit $LASTEXITCODE
} finally {
  Remove-Item -LiteralPath $Work, $Report -Recurse -Force -ErrorAction SilentlyContinue
}
'@

# Every day as SYSTEM, at the first chance after 10:00 plus up to two hours,
# on battery too.
$Ps = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$Action = New-ScheduledTaskAction -Execute $Ps `
  -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File `"$Job`""
$Trigger = New-ScheduledTaskTrigger -Daily -At '10:00' -RandomDelay (New-TimeSpan -Hours 2)
$Settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -AllowStartIfOnBatteries `
  -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Hours 1)
$Principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
Register-ScheduledTask -TaskName 'Trustabl Discover' -Action $Action -Trigger $Trigger `
  -Settings $Settings -Principal $Principal -Force | Out-Null
Start-ScheduledTask -TaskName 'Trustabl Discover'
