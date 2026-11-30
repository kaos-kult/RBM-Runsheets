<#
.SYNOPSIS
  Checks a studio PC against the set-up checklist (design 15.2a). Changes nothing.
  Run as administrator. Prints PASS / FAIL for each item and exits 1 if any fail.

.EXAMPLE
  .\Test-RbmStudio.ps1 -Studio A -NucAddress 10.0.1.5
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)] [ValidateSet("A", "B")] [string] $Studio,
    [Parameter(Mandatory)] [string] $NucAddress,
    [string] $StudioUser = "Studio",
    [string] $InstallDir = "C:\RBM",
    # Skip checks that need the player running (used straight after install, before a restart).
    [switch] $SkipRunningChecks
)
$fails = 0
function Check($name, [scriptblock] $test, $fix) {
    $ok = $false
    try { $ok = [bool](& $test) } catch { $ok = $false }
    if ($ok) { Write-Host ("  PASS  {0}" -f $name) -ForegroundColor Green }
    else {
        $script:fails++
        Write-Host ("  FAIL  {0}" -f $name) -ForegroundColor Red
        if ($fix) { Write-Host ("        fix: {0}" -f $fix) -ForegroundColor Yellow }
    }
}
function Reg($path, $name) { (Get-ItemProperty -Path $path -Name $name -ErrorAction Stop).$name }
function PowerAC($sub, $setting) {
    $q = powercfg /query SCHEME_CURRENT $sub $setting | Select-String "Current AC Power Setting Index"
    if (-not $q) { return $null }
    [Convert]::ToInt32(($q.Line -split ":")[-1].Trim(), 16)
}
$exe = Join-Path $InstallDir "rbm.exe"
Write-Host "RBM studio check, Studio $Studio, $(Get-Date -Format 'ddd d MMM yyyy HH:mm')" -ForegroundColor Cyan

Write-Host "Program"
Check "rbm.exe is installed" { Test-Path $exe } "run Install-RbmStudio.ps1"
Check "rbm.exe isn't marked as downloaded (SmartScreen)" { -not (Get-Item $exe -Stream Zone.Identifier -ErrorAction SilentlyContinue) } "Unblock-File $exe"
Check "rbm.json is this studio's paired file" {
    $c = Get-Content -Raw (Join-Path $InstallDir "rbm.json") | ConvertFrom-Json
    $c.role -eq "player" -and $c.player.studio -eq $Studio -and $c.player.key.Length -ge 32
} "copy the file 'rbm pair' printed for Studio $Studio"
Check "Defender skips C:\RBM" { (Get-MpPreference).ExclusionPath -contains $InstallDir } "Add-MpPreference -ExclusionPath $InstallDir"

Write-Host "Starting by itself"
Check "the $StudioUser account exists" { Get-LocalUser $StudioUser -ErrorAction Stop } "Install-RbmStudio.ps1 creates it"
# An existing account the studio already uses may be an administrator; that's allowed, but worth knowing.
if (Get-LocalGroupMember Administrators -ErrorAction SilentlyContinue | Where-Object { $_.Name -like "*\$StudioUser" }) {
    Write-Host ("  NOTE  {0} is an administrator, so presenters signed in as it can change Windows settings" -f $StudioUser) -ForegroundColor Yellow
}
Check "signs in as $StudioUser automatically" {
    $wl = "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon"
    (Reg $wl AutoAdminLogon) -eq "1" -and (Reg $wl DefaultUserName) -eq $StudioUser
} "Install-RbmStudio.ps1 (without -NoAutoLogon), or Sysinternals Autologon"
Check "player task starts at $StudioUser's sign-in, with no time limit" {
    $t = Get-ScheduledTask -TaskName "RBM Studio Player"
    $t.Settings.ExecutionTimeLimit -eq "PT0S" -and -not $t.Settings.DisallowStartIfOnBatteries -and
        -not $t.Settings.StopIfGoingOnBatteries -and $t.Triggers[0].UserId -like "*$StudioUser"
} "re-run Install-RbmStudio.ps1"
Check "settings task re-applies sound and notification settings" { Get-ScheduledTask -TaskName "RBM Studio Settings" } "re-run Install-RbmStudio.ps1"

Write-Host "Network"
Check "TCP 8710 allowed from the NUC only, on every profile" {
    $r = Get-NetFirewallRule -DisplayName "RBM sync from NUC" | Where-Object Enabled -eq "True"
    $a = $r | Get-NetFirewallAddressFilter
    $r -and $r.Profile -eq "Any" -and ($a.RemoteAddress -contains $NucAddress)
} "re-run Install-RbmStudio.ps1 -NucAddress $NucAddress"
Check "Windows time is synchronised" { (w32tm /query /status) -match "Source" -and -not ((w32tm /query /status) -match "Local CMOS Clock") } "w32tm /resync, and check the time source"

Write-Host "Nothing can interrupt a show"
Check "never sleeps (mains)" { (PowerAC SUB_SLEEP STANDBYIDLE) -eq 0 } "powercfg /change standby-timeout-ac 0"
Check "screen stays on (mains)" { (PowerAC SUB_VIDEO VIDEOIDLE) -eq 0 } "powercfg /change monitor-timeout-ac 0"
Check "USB power saving off" { (PowerAC 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226) -eq 0 } "re-run Install-RbmStudio.ps1"
Check "Windows Update never restarts while signed in" {
    (Reg "HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU" NoAutoRebootWithLoggedOnUsers) -eq 1
} "re-run Install-RbmStudio.ps1"
Check "no Windows start-up sound" {
    (Reg "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\LogonUI\BootAnimation" DisableStartupSound) -eq 1
} "re-run Install-RbmStudio.ps1"
Check "only one sound output is enabled (e.g. monitor HDMI audio is disabled)" {
    # Playback endpoints have instance IDs starting SWD\MMDEVAPI\{0.0.0.  (recording ones are {0.0.1.).
    $outs = @(Get-PnpDevice -Class AudioEndpoint -Status OK -ErrorAction Stop |
        Where-Object { $_.InstanceId -like "SWD\MMDEVAPI\{0.0.0.*" })
    $outs | ForEach-Object { Write-Host ("        output: {0}" -f $_.FriendlyName) }
    $outs.Count -eq 1
} "Settings > System > Sound > the extra output (e.g. the monitor) > Don't allow; or disable the display audio device in Device Manager"
Check "Brave, Chrome or Edge is installed for the studio screen" {
    @("$env:ProgramFiles\BraveSoftware\Brave-Browser\Application\brave.exe", "${env:ProgramFiles(x86)}\BraveSoftware\Brave-Browser\Application\brave.exe",
      "$env:ProgramFiles\Google\Chrome\Application\chrome.exe", "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe") |
        Where-Object { Test-Path $_ } | Select-Object -First 1
} "install Brave (or Chrome) for all users"

if (-not $SkipRunningChecks) {
    Write-Host "Running now (sign in as $StudioUser first, then run this as administrator)"
    Check "the player is running" { Get-Process rbm -ErrorAction Stop } "check Task Scheduler > RBM Studio Player > History, and C:\RBM\logs"
    Check "the studio screen answers" { (Invoke-WebRequest -UseBasicParsing http://127.0.0.1:8711/state -TimeoutSec 5).StatusCode -eq 200 } "see C:\RBM\logs"
    Check "the sync port is listening" { Get-NetTCPConnection -LocalPort 8710 -State Listen -ErrorAction Stop } "see C:\RBM\logs"
    Check "the studio screen is open in its own browser window" {
        Get-CimInstance Win32_Process -Filter "Name='brave.exe' OR Name='chrome.exe' OR Name='msedge.exe'" |
            Where-Object { $_.CommandLine -like "*127.0.0.1:8711*" } | Select-Object -First 1
    } "the player opens it within a few seconds of starting; see C:\RBM\logs"
    Check "studio settings applied at sign-in" {
        $l = Get-Content "C:\RBM\logs\studio-settings.log" -Tail 6 -ErrorAction Stop
        ($l -match "No Sounds") -and ($l -match "volume 100%")
    } "check C:\RBM\logs\studio-settings.log"
    Write-Host "  ----  sound output (rbm audio-check):"
    & $exe audio-check
    if ($LASTEXITCODE -ne 0) { $fails++; Write-Host "  FAIL  sound output" -ForegroundColor Red }
    Write-Host "        Is that device name the desk channel? If not, set it as the default output." -ForegroundColor Yellow
}

Write-Host ""
if ($fails -eq 0) { Write-Host "All checks passed." -ForegroundColor Green; exit 0 }
Write-Host "$fails check(s) failed." -ForegroundColor Red
exit 1
