<#
.SYNOPSIS
  Runs as the Studio account at every sign-in (registered by Install-RbmStudio.ps1).
  Design 15.2a: the desk channel is the PC's only sound output, so any Windows
  sound would go to air.

  - Windows sound scheme: No Sounds
  - notifications and Do Not Disturb prompts: off
  - master volume: 100%, unmuted
#>
$ErrorActionPreference = "Continue"
$log = "C:\RBM\logs\studio-settings.log"
function Log($t) { Add-Content -Path $log -Value ("{0:yyyy-MM-dd HH:mm:ss}  {1}" -f (Get-Date), $t) -ErrorAction SilentlyContinue }

# 1. No Sounds: select the ".None" scheme and blank every event's current sound.
try {
    Set-ItemProperty "HKCU:\AppEvents\Schemes" -Name "(Default)" -Value ".None"
    Get-ChildItem "HKCU:\AppEvents\Schemes\Apps" -Recurse -ErrorAction SilentlyContinue |
        Where-Object { $_.PSChildName -eq ".Current" } |
        ForEach-Object { Set-ItemProperty -Path $_.PSPath -Name "(Default)" -Value "" }
    Log "sound scheme: No Sounds"
} catch { Log "sound scheme failed: $_" }

# 2. Notifications off (toasts and the notification centre).
try {
    $pn = "HKCU:\Software\Microsoft\Windows\CurrentVersion\PushNotifications"
    New-Item -Path $pn -Force | Out-Null
    Set-ItemProperty $pn ToastEnabled 0 -Type DWord
    $ns = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings"
    New-Item -Path $ns -Force | Out-Null
    Set-ItemProperty $ns NOC_GLOBAL_SETTING_TOASTS_ENABLED 0 -Type DWord
    Log "notifications off"
} catch { Log "notifications failed: $_" }

# 3. Master volume 100% and unmuted, through the Windows Core Audio API.
try {
    Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
[Guid("5CDF2C82-841E-4546-9722-0CF74078229A"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
interface IAudioEndpointVolume {
    int f0(); int f1(); int f2(); int f3();
    int SetMasterVolumeLevelScalar(float level, Guid ctx);
    int f5(); int GetMasterVolumeLevelScalar(out float level);
    int f7(); int f8(); int f9(); int f10();
    int SetMute([MarshalAs(UnmanagedType.Bool)] bool mute, Guid ctx);
    int GetMute(out bool mute);
}
[Guid("D666063F-1587-4E43-81F1-B948E807363F"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
interface IMMDevice { int Activate(ref Guid id, int ctx, IntPtr p, [MarshalAs(UnmanagedType.IUnknown)] out object o); }
[Guid("A95664D2-9614-4F35-A746-DE8DB63617E6"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
interface IMMDeviceEnumerator { int f(); int GetDefaultAudioEndpoint(int flow, int role, out IMMDevice dev); }
[ComImport, Guid("BCDE0395-E52F-467C-8E3D-C4579291692E")] class MMDeviceEnumerator { }
public static class RbmVolume {
    static IAudioEndpointVolume Vol() {
        var e = (IMMDeviceEnumerator)new MMDeviceEnumerator();
        IMMDevice d; Marshal.ThrowExceptionForHR(e.GetDefaultAudioEndpoint(0, 0, out d));
        var id = typeof(IAudioEndpointVolume).GUID; object o;
        Marshal.ThrowExceptionForHR(d.Activate(ref id, 23, IntPtr.Zero, out o));
        return (IAudioEndpointVolume)o;
    }
    public static void Full() {
        var v = Vol();
        Marshal.ThrowExceptionForHR(v.SetMute(false, Guid.Empty));
        Marshal.ThrowExceptionForHR(v.SetMasterVolumeLevelScalar(1.0f, Guid.Empty));
    }
}
"@
    [RbmVolume]::Full()
    Log "volume 100%, unmuted"
} catch { Log "volume failed: $_" }
