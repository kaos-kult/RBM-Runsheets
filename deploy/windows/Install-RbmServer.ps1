<#
.SYNOPSIS
  Installs the RBM server on the NUC (Windows 11). Design sections 15.2 and 15.2a.

.DESCRIPTION
  Run once, in an elevated (Run as administrator) Windows PowerShell, from the
  folder that contains rbm.exe. Safe to run again: each step checks first.

  It will:
    1. copy rbm.exe to C:\RBM and unblock it
    2. write C:\RBM\rbm.json (only if it doesn't exist yet)
    3. create the local account "rbm-svc" that the server runs as
    4. exclude C:\RBM from Defender scanning (so a scan never stalls the database)
    5. allow the management pages (TCP 8700) from the management VLAN only
    6. register the start-up task: runs at boot, signed in or not, no time limit,
       not stopped on battery, restarted every minute if it fails
    7. stop the NUC sleeping, and stop Windows Update restarting it while signed in
    8. start the server

.EXAMPLE
  .\Install-RbmServer.ps1 -ListenAddress 10.0.1.5 -ManagementSubnet 10.0.1.0/24 -OffsiteBackupDir \\nas\rbm-backup
#>
[CmdletBinding()]
param(
    # The NUC's address on the management VLAN. The pages listen on this address only.
    [Parameter(Mandatory)] [string] $ListenAddress,
    # Who may open the management pages, e.g. 10.0.1.0/24 (include the WireGuard range too, comma-separated).
    [Parameter(Mandatory)] [string[]] $ManagementSubnet,
    # Off-machine backup folder, e.g. \\nas\rbm-backup. Required by design 15.3; you're nagged daily until it's set.
    [string] $OffsiteBackupDir = "",
    # ntfy topic for alerts. Leave empty to generate a long random one (ntfy.sh topics are public).
    [string] $NtfyTopic = "",
    # Outside heartbeat URL, e.g. https://hc-ping.com/<uuid> (design 11).
    [string] $HeartbeatUrl = "",
    # The website's MetaRadio program guide feed; the programme grid follows it (design 4.7).
    [string] $GuideUrl = "https://www.rbm.org.au/wp-json/metaradio/v1/stationguide/?station=1",
    [string] $InstallDir = "C:\RBM",
    [string] $ServiceUser = "rbm-svc",
    [string] $Source = $PSScriptRoot
)
$ErrorActionPreference = "Stop"

function Step($n, $text) { Write-Host ""; Write-Host "[$n] $text" -ForegroundColor Cyan }
function Done($text) { Write-Host "    OK  $text" -ForegroundColor Green }
function Warn($text) { Write-Host "    !!  $text" -ForegroundColor Yellow }

$me = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
if (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "Run this in PowerShell opened with 'Run as administrator'."
}
$exe = Join-Path $InstallDir "rbm.exe"
$config = Join-Path $InstallDir "rbm.json"

Step 1 "Program files"
New-Item -ItemType Directory -Force -Path $InstallDir, (Join-Path $InstallDir "data"), (Join-Path $InstallDir "logs") | Out-Null
$srcExe = Join-Path $Source "rbm.exe"
if (-not (Test-Path $srcExe)) { throw "rbm.exe not found in $Source" }
if ((Resolve-Path $srcExe).Path -ne (Join-Path (Resolve-Path $InstallDir).Path "rbm.exe")) {
    $task = Get-ScheduledTask -TaskName "RBM Server" -ErrorAction SilentlyContinue
    if ($task) { Stop-ScheduledTask -TaskName "RBM Server"; Start-Sleep 2 }
    Copy-Item $srcExe $exe -Force
}
Unblock-File $exe
Done "rbm.exe in $InstallDir"

Step 2 "Settings file"
if (Test-Path $config) {
    Done "$config already exists; left as it is"
} else {
    if ($NtfyTopic -eq "") {
        $chars = "abcdefghijkmnopqrstuvwxyz23456789".ToCharArray()
        $NtfyTopic = "rbm-" + (-join (1..28 | ForEach-Object { $chars | Get-Random }))
    }
    $cfg = [ordered]@{
        role   = "server"
        server = [ordered]@{
            listen           = "${ListenAddress}:8700"
            syncIntervalSec  = 60
            offsiteBackupDir = $OffsiteBackupDir
            guideUrl         = $GuideUrl
            notify           = [ordered]@{ ntfyTopic = $NtfyTopic; heartbeatUrl = $HeartbeatUrl }
        }
    }
    # Plain UTF-8 without a byte-order mark (Windows PowerShell's -Encoding UTF8 adds one).
    [IO.File]::WriteAllText($config, ($cfg | ConvertTo-Json -Depth 5), (New-Object Text.UTF8Encoding $false))
    Done "wrote $config"
    Write-Host "    Alerts go to the ntfy topic:  $NtfyTopic" -ForegroundColor White
    Write-Host "    Subscribe to it in the ntfy app on your phone now." -ForegroundColor White
}
if ($OffsiteBackupDir -eq "") { Warn "No off-site backup folder set. Edit offsiteBackupDir in $config (design 15.3)." }

Step 3 "Service account '$ServiceUser'"
$cred = $null
if (-not (Get-LocalUser -Name $ServiceUser -ErrorAction SilentlyContinue)) {
    $cred = Get-Credential -UserName $ServiceUser -Message "Choose a password for the RBM service account (you won't need it day to day)"
    New-LocalUser -Name $ServiceUser -Password $cred.Password -PasswordNeverExpires -UserMayNotChangePassword `
        -Description "Runs the RBM sponsorship server" | Out-Null
    Done "created $ServiceUser"
} else {
    Done "$ServiceUser exists"
}
icacls $InstallDir /grant "${ServiceUser}:(OI)(CI)M" /T /Q | Out-Null
Done "$ServiceUser can write to $InstallDir"
# A start-up task that runs "whether signed in or not" signs its account in as a
# batch job. Windows only lets administrators and a few groups do that by default,
# and otherwise refuses silently (error 0x80070569), so grant the right.
$sid = (New-Object Security.Principal.NTAccount $ServiceUser).Translate([Security.Principal.SecurityIdentifier]).Value
$tmp = Join-Path $env:TEMP "rbm-rights"
secedit /export /cfg "$tmp.cfg" /areas USER_RIGHTS | Out-Null
$line = (Select-String -Path "$tmp.cfg" -Pattern '^SeBatchLogonRight' | Select-Object -First 1).Line
if ($line -notmatch [regex]::Escape("*$sid")) {
    if (-not $line) { $line = "SeBatchLogonRight = *S-1-5-32-544" }
    $inf = "[Unicode]`r`nUnicode=yes`r`n[Version]`r`nsignature=`"`$CHICAGO`$`"`r`nRevision=1`r`n[Privilege Rights]`r`n$line,*$sid`r`n"
    [IO.File]::WriteAllText("$tmp.inf", $inf, [Text.Encoding]::Unicode)
    secedit /configure /db "$tmp.sdb" /cfg "$tmp.inf" /areas USER_RIGHTS /quiet | Out-Null
}
Remove-Item "$tmp.cfg", "$tmp.inf", "$tmp.sdb" -ErrorAction SilentlyContinue
Done "$ServiceUser may run as a start-up task (log on as a batch job)"
if ($OffsiteBackupDir -like "\\*") {
    Warn "Make sure $ServiceUser (or this PC's account) can write to $OffsiteBackupDir."
}

Step 4 "Defender exclusion"
Add-MpPreference -ExclusionPath $InstallDir
Done "$InstallDir excluded from scanning"

Step 5 "Firewall: management pages from the management VLAN only"
Get-NetFirewallRule -DisplayName "RBM management pages" -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName "RBM management pages" -Direction Inbound -Protocol TCP -LocalPort 8700 `
    -RemoteAddress $ManagementSubnet -Profile Any -Action Allow | Out-Null
Done "TCP 8700 allowed from $($ManagementSubnet -join ', ')"

Step 6 "Start-up task"
if (-not $cred) {
    $cred = Get-Credential -UserName $ServiceUser -Message "Password of $ServiceUser (to register the start-up task)"
}
$action = New-ScheduledTaskAction -Execute $exe -Argument "server --config `"$config`"" -WorkingDirectory $InstallDir
$trigger = New-ScheduledTaskTrigger -AtStartup
# Also every minute, forever: if the server isn't running (it stopped, or was
# stopped), this starts it; if it is, IgnoreNew below makes this do nothing.
$trigger.Repetition = (New-ScheduledTaskTrigger -Once -At (Get-Date) -RepetitionInterval (New-TimeSpan -Minutes 1)).Repetition
# No time limit, run on battery, never stopped when idle, restarted every
# minute if it fails (design 15.2: every default that could stop it is off).
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries -DontStopOnIdleEnd -StartWhenAvailable -RestartCount 999 `
    -RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew
Register-ScheduledTask -TaskName "RBM Server" -Action $action -Trigger $trigger -Settings $settings `
    -User $ServiceUser -Password $cred.GetNetworkCredential().Password -RunLevel Limited -Force | Out-Null
Export-ScheduledTask -TaskName "RBM Server" | Set-Content -Encoding Unicode (Join-Path $InstallDir "rbm-server-task.xml")
Done "task 'RBM Server' registered (copy saved as rbm-server-task.xml)"

Step 7 "Power and Windows Update"
powercfg /change standby-timeout-ac 0 | Out-Null
powercfg /change hibernate-timeout-ac 0 | Out-Null
$au = "HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU"
New-Item -Path $au -Force | Out-Null
Set-ItemProperty $au NoAutoRebootWithLoggedOnUsers 1 -Type DWord
Done "never sleeps; Windows Update won't restart it while someone is signed in"
# Windows time: the service is often set to start only on demand, so the clock drifts.
# The player corrects for its offset from the NUC anyway (design 13), but logs and
# reports are easier to trust with a synchronised clock.
Set-Service w32time -StartupType Automatic
Start-Service w32time -ErrorAction SilentlyContinue
w32tm /config /manualpeerlist:"0.au.pool.ntp.org,0x8 1.au.pool.ntp.org,0x8 time.windows.com,0x8" /syncfromflags:manual /update | Out-Null
w32tm /resync /force | Out-Null
if ((w32tm /query /status) -match "Local CMOS Clock|Free-running") { Warn "Windows time couldn't reach a time server yet (UDP 123 to the internet). It keeps trying." }
else { Done "Windows time synchronised" }


Step 8 "Start"
Start-ScheduledTask -TaskName "RBM Server"
Start-Sleep 5
try {
    $null = Invoke-WebRequest -UseBasicParsing "http://${ListenAddress}:8700/login" -TimeoutSec 10
    Done "management pages answer on http://${ListenAddress}:8700"
} catch {
    Warn "The pages don't answer yet. Check $InstallDir\logs and Task Scheduler > RBM Server > History."
}

Write-Host ""
Write-Host "Next steps (see WINDOWS-SETUP.md):" -ForegroundColor White
Write-Host "  cd $InstallDir"
Write-Host "  .\rbm.exe user --config rbm.json --name <you> --role admin"
Write-Host "  .\rbm.exe import --config rbm.json --station station.json --library `"<promo library folder>`""
Write-Host "  .\rbm.exe pair --config rbm.json --studio A --address <studio A IP>:8710 --out studioA-rbm.json"
