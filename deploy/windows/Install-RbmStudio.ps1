<#
.SYNOPSIS
  Sets up a studio PC (Windows) for the RBM player. Design sections 6, 7.4, 15.2 and 15.2a.

.DESCRIPTION
  Run once, in an elevated (Run as administrator) Windows PowerShell, from a
  folder containing rbm.exe, Set-StudioUserSettings.ps1, Test-RbmStudio.ps1 and
  the rbm.json that `rbm pair` printed for this studio. Safe to run again.

  There is no fallback (R45), so this makes sure Windows itself can't
  interrupt a show (R49):
    1. copies rbm.exe and this studio's rbm.json to C:\RBM
    2. creates the standard (non-admin) "Studio" account and signs it in automatically
    3. starts the player when Studio signs in; it supervises itself and keeps the
       studio screen open (Brave, Chrome or Edge, in its own browser profile;
       full screen, or a normal window with -Screen window)
    4. re-applies the Studio account's settings at every sign-in: no Windows sounds,
       no notifications, volume 100% and unmuted
    5. lets in only the NUC and the other studio PC, on TCP 8710, on every network profile
    6. excludes C:\RBM from Defender scanning
    7. never sleeps, no screen-off, no USB power saving
    8. Windows Update: installs at 03:00, never restarts while Studio is signed in
    9. no Windows start-up sound (and no Edge first-run screens, if Edge is there)
   10. runs Test-RbmStudio.ps1 to check everything

.EXAMPLE
  .\Install-RbmStudio.ps1 -Studio A -NucAddress 10.0.1.5 -PeerAddress 10.0.2.12
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)] [ValidateSet("A", "B")] [string] $Studio,
    # The NUC's address as the studio PC sees it (the only server allowed to sync).
    [Parameter(Mandatory)] [string] $NucAddress,
    # The other studio PC's address on the presenter VLAN (design 7.4). Leave empty if there's only one.
    [string] $PeerAddress = "",
    # The file `rbm pair` printed for this studio.
    [string] $PairConfig = (Join-Path $PSScriptRoot "rbm.json"),
    # The account the player runs in. Use the account the studio PC already signs in to (e.g. RBM)
    # if presenters use it for other things; the default creates a dedicated standard account.
    [string] $StudioUser = "Studio",
    # How the studio screen opens: "kiosk" (full screen) or "window" (a normal window that can be
    # moved and minimised, for a PC presenters also use for other things).
    [ValidateSet("kiosk", "window")] [string] $Screen = "kiosk",
    # Leave automatic sign-in off (not recommended: after a restart nobody would bring the player back).
    [switch] $NoAutoLogon,
    [string] $InstallDir = "C:\RBM",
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

Step 1 "Program files and this studio's settings"
New-Item -ItemType Directory -Force -Path $InstallDir, (Join-Path $InstallDir "data"), (Join-Path $InstallDir "logs") | Out-Null
foreach ($f in "rbm.exe", "Set-StudioUserSettings.ps1", "Test-RbmStudio.ps1") {
    $src = Join-Path $Source $f
    if (-not (Test-Path $src)) { throw "$f not found in $Source" }
    $dst = Join-Path $InstallDir $f
    if ((Resolve-Path $src).Path -ne $dst) {
        if ($f -eq "rbm.exe") { Get-Process rbm -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep 1 }
        Copy-Item $src $dst -Force
    }
    Unblock-File $dst
}
if (-not (Test-Path $PairConfig)) { throw "The paired rbm.json wasn't found at $PairConfig. Run 'rbm pair' on the NUC first." }
$cfg = Get-Content -Raw $PairConfig | ConvertFrom-Json
if ($cfg.role -ne "player" -or $cfg.player.studio -ne $Studio) { throw "$PairConfig isn't the paired file for Studio $Studio." }
$p = $cfg.player
function SetProp($obj, $name, $value) {
    if ($obj.PSObject.Properties[$name]) { $obj.$name = $value } else { $obj | Add-Member -NotePropertyName $name -NotePropertyValue $value }
}
SetProp $p "listen" ":8710"
SetProp $p "uiListen" "127.0.0.1:8711"
SetProp $p "audio" "default"
SetProp $p "dataDir" "data"
SetProp $p "screen" $Screen
if ($PeerAddress -ne "") { SetProp $p "peerAddress" "${PeerAddress}:8710" }
# Plain UTF-8 without a byte-order mark (Windows PowerShell's -Encoding UTF8 adds one).
[IO.File]::WriteAllText($config, ($cfg | ConvertTo-Json -Depth 5), (New-Object Text.UTF8Encoding $false))
Done "C:\RBM\rbm.json for Studio $Studio"

Step 2 "The '$StudioUser' account and automatic sign-in"
$cred = $null
if (-not (Get-LocalUser -Name $StudioUser -ErrorAction SilentlyContinue)) {
    $cred = Get-Credential -UserName $StudioUser -Message "Choose a password for the studio account (a standard, non-admin account)"
    New-LocalUser -Name $StudioUser -Password $cred.Password -PasswordNeverExpires -UserMayNotChangePassword `
        -Description "Runs the RBM studio screen" | Out-Null
    Add-LocalGroupMember -Group "Users" -Member $StudioUser -ErrorAction SilentlyContinue
    Done "created $StudioUser (standard user)"
} else { Done "$StudioUser exists" }
icacls $InstallDir /grant "${StudioUser}:(OI)(CI)RX" /T /Q | Out-Null
icacls (Join-Path $InstallDir "data") /grant "${StudioUser}:(OI)(CI)M" /T /Q | Out-Null
icacls (Join-Path $InstallDir "logs") /grant "${StudioUser}:(OI)(CI)M" /T /Q | Out-Null
Done "$StudioUser can run the player and write its data and logs (but can't replace rbm.exe)"
if (-not $NoAutoLogon) {
    if (-not $cred) { $cred = Get-Credential -UserName $StudioUser -Message "Password of $StudioUser (for automatic sign-in)" }
    $wl = "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon"
    Set-ItemProperty $wl AutoAdminLogon "1"
    Set-ItemProperty $wl DefaultUserName $StudioUser
    Set-ItemProperty $wl DefaultDomainName $env:COMPUTERNAME
    Set-ItemProperty $wl DefaultPassword $cred.GetNetworkCredential().Password
    Done "signs in as $StudioUser automatically after any restart"
    Warn "Windows keeps this password readable by administrators of this PC. Sysinternals Autologon stores it encrypted instead, if you prefer."
}

Step 3 "Start the player at sign-in"
$common = @{
    Settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries `
        -DontStopIfGoingOnBatteries -DontStopOnIdleEnd -StartWhenAvailable -RestartCount 999 `
        -RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew
    Principal = New-ScheduledTaskPrincipal -UserId $StudioUser -LogonType Interactive -RunLevel Limited
    Trigger = New-ScheduledTaskTrigger -AtLogOn -User $StudioUser
}
# The player runs in Studio's own session, so it uses that session's default sound output.
# --background: no console window for a presenter to close. The trigger also
# repeats every minute: if the player isn't running it starts again, and if it
# is, IgnoreNew makes the repeat do nothing.
$playerTrigger = New-ScheduledTaskTrigger -AtLogOn -User $StudioUser
$playerTrigger.Repetition = (New-ScheduledTaskTrigger -Once -At (Get-Date) -RepetitionInterval (New-TimeSpan -Minutes 1)).Repetition
Register-ScheduledTask -TaskName "RBM Studio Player" -Force -Settings $common.Settings -Principal $common.Principal -Trigger $playerTrigger `
    -Action (New-ScheduledTaskAction -Execute $exe -Argument "player --background --config `"$config`"" -WorkingDirectory $InstallDir) | Out-Null
Export-ScheduledTask -TaskName "RBM Studio Player" | Set-Content -Encoding Unicode (Join-Path $InstallDir "rbm-player-task.xml")
Done "task 'RBM Studio Player': no console window, restarted within a minute if it stops (copy saved as rbm-player-task.xml)"

Step 4 "Studio account settings at every sign-in"
$ps = "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe"
Register-ScheduledTask -TaskName "RBM Studio Settings" -Force @common `
    -Action (New-ScheduledTaskAction -Execute $ps -Argument "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$InstallDir\Set-StudioUserSettings.ps1`"") | Out-Null
Done "no Windows sounds, no notifications, volume 100% (re-applied at each sign-in)"

Step 5 "Firewall: only the NUC and the other studio, on TCP 8710"
Get-NetFirewallRule -DisplayName "RBM sync from NUC", "RBM from other studio" -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName "RBM sync from NUC" -Direction Inbound -Protocol TCP -LocalPort 8710 `
    -RemoteAddress $NucAddress -Profile Any -Action Allow -Program $exe | Out-Null
Done "TCP 8710 from the NUC ($NucAddress), all network profiles"
if ($PeerAddress -ne "") {
    New-NetFirewallRule -DisplayName "RBM from other studio" -Direction Inbound -Protocol TCP -LocalPort 8710 `
        -RemoteAddress $PeerAddress -Profile Any -Action Allow -Program $exe | Out-Null
    Done "TCP 8710 from the other studio ($PeerAddress)"
}
Warn "Windows may ask whether to allow rbm.exe the first time it runs. Choose Cancel or close the prompt: the rules above are all it needs."

Step 6 "Defender"
Add-MpPreference -ExclusionPath $InstallDir
Done "$InstallDir excluded from scanning"

Step 7 "Power"
powercfg /change standby-timeout-ac 0 | Out-Null
powercfg /change monitor-timeout-ac 0 | Out-Null
powercfg /change hibernate-timeout-ac 0 | Out-Null
powercfg /hibernate off | Out-Null
# USB selective suspend off (sub-group 2a737441..., setting 48e6b7a6...): a USB sound interface must never sleep.
powercfg /setacvalueindex SCHEME_CURRENT 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 0 | Out-Null
powercfg /setdcvalueindex SCHEME_CURRENT 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 0 | Out-Null
powercfg /setactive SCHEME_CURRENT | Out-Null
# Windows time: the service is often set to start only on demand, so the clock drifts.
# The player corrects for its offset from the NUC anyway (design 13), but logs and
# reports are easier to trust with a synchronised clock.
Set-Service w32time -StartupType Automatic
Start-Service w32time -ErrorAction SilentlyContinue
w32tm /config /manualpeerlist:"0.au.pool.ntp.org,0x8 1.au.pool.ntp.org,0x8 time.windows.com,0x8" /syncfromflags:manual /update | Out-Null
w32tm /resync /force | Out-Null
if ((w32tm /query /status) -match "Local CMOS Clock|Free-running") { Warn "Windows time couldn't reach a time server yet (UDP 123 to the internet). It keeps trying." }
else { Done "Windows time synchronised" }

Done "never sleeps, screen stays on, USB power saving off"

Step 8 "Windows Update"
$au = "HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU"
New-Item -Path $au -Force | Out-Null
Set-ItemProperty $au NoAutoRebootWithLoggedOnUsers 1 -Type DWord   # never restart while Studio is signed in
Set-ItemProperty $au AUOptions 4 -Type DWord                       # download and install on a schedule
Set-ItemProperty $au ScheduledInstallDay 0 -Type DWord             # every day
Set-ItemProperty $au ScheduledInstallTime 3 -Type DWord            # at 03:00
$ux = "HKLM:\SOFTWARE\Microsoft\WindowsUpdate\UX\Settings"
New-Item -Path $ux -Force | Out-Null
Set-ItemProperty $ux ActiveHoursStart 6 -Type DWord                # Windows allows at most 18 active hours:
Set-ItemProperty $ux ActiveHoursEnd 0 -Type DWord                  # 06:00 to midnight
Done "installs at 03:00; never restarts while Studio is signed in"
Warn "These are Windows Pro/Enterprise policies. On Windows Home they may be ignored: check Settings > Windows Update."
Warn "Updates that need a restart wait for one. Restart the PC by hand in a quiet hour every few weeks."

Step 9 "Start-up sound and browser"
$edge = "HKLM:\SOFTWARE\Policies\Microsoft\Edge"
New-Item -Path $edge -Force | Out-Null
Set-ItemProperty $edge HideFirstRunExperience 1 -Type DWord
$boot = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\LogonUI\BootAnimation"
New-Item -Path $boot -Force | Out-Null
Set-ItemProperty $boot DisableStartupSound 1 -Type DWord
Done "no Windows start-up sound"
$browsers = @("$env:ProgramFiles\BraveSoftware\Brave-Browser\Application\brave.exe",
    "${env:ProgramFiles(x86)}\BraveSoftware\Brave-Browser\Application\brave.exe",
    "$env:ProgramFiles\Google\Chrome\Application\chrome.exe",
    "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe") | Where-Object { Test-Path $_ }
if ($browsers) { Done ("the studio screen will open in " + (Split-Path -Leaf @($browsers)[0]) + " ($Screen)") }
else { Warn "No Brave, Chrome or Edge installed for all users. If Brave is installed only for the $StudioUser account that's fine; otherwise install one." }

Step 10 "Check"
& (Join-Path $InstallDir "Test-RbmStudio.ps1") -Studio $Studio -NucAddress $NucAddress -StudioUser $StudioUser -InstallDir $InstallDir -SkipRunningChecks
Write-Host ""
Write-Host "Restart the PC. It should sign in as $StudioUser and open the studio screen by itself." -ForegroundColor White
Write-Host "Then run Test-RbmStudio.ps1 again (as administrator) for the full check, including sound." -ForegroundColor White
