# Setting up the NUC and studio PCs

This covers stage 2 (the server on the NUC) and stage 3 (studio PCs, off air in test mode) of the rollout in `docs/DESIGN.md` section 20.

> **These scripts haven't been run on Windows yet.** On a Mac (with PowerShell 7.7 and PSScriptAnalyzer) they have been checked as far as is possible:
> - they parse;
> - the linter finds no errors, using its Windows PowerShell 5.1 compatibility rules;
> - they are plain ASCII, so 5.1 reads them correctly;
> - the embedded C# volume code compiles;
> - the parts that write `rbm.json` were run for real, and `rbm.exe` starts from the result.
>
> Everything that touches Windows itself is still untested: accounts, scheduled tasks, firewall rules, registry policies, `powercfg`, Defender, automatic sign-in and the audio calls. Run them on Studio B before Studio A. Each step prints OK or a warning, and `Test-RbmStudio.ps1` checks the result.

## What you need

- `rbm.exe` (Windows build): `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o rbm.exe ./cmd/rbm`
- **This folder:**
  - `Install-RbmServer.ps1`
  - `Install-RbmStudio.ps1`
  - `Set-StudioUserSettings.ps1`
  - `Test-RbmStudio.ps1`
- **Addresses:**
  - the NUC's on the management VLAN
  - each studio PC's on the presenter VLAN
  - the management VLAN's range (and the WireGuard range)
- **An off-site backup folder** the NUC can write to, for example `\\nas\rbm-backup`.
- **The ntfy app** on your phone.

Open every PowerShell window with **Run as administrator**. If scripts are blocked, allow them for that window only:

```powershell
Set-ExecutionPolicy -Scope Process Bypass
```

## 1. The NUC

1. Copy `rbm.exe` and `Install-RbmServer.ps1` into one folder on the NUC, then run:

   ```powershell
   .\Install-RbmServer.ps1 -ListenAddress 10.0.1.5 -ManagementSubnet 10.0.1.0/24,10.8.0.0/24 -OffsiteBackupDir \\nas\rbm-backup
   ```

   - `-ManagementSubnet` lists who may open the management pages. At RBM that's `10.1.2.0/24,10.89.1.0/24,100.64.0.0/10`: the management VLAN, WireGuard, and Tailscale. The station's PCs run Tailscale, and a PC with Tailscale on may reach the NUC through it, arriving from its 100.x address; without that range the pages just time out.
   - It asks for a password for the `rbm-svc` account, which the server runs as.
   - It prints the ntfy topic. Subscribe to it on your phone straight away.
   - Optional: add `-HeartbeatUrl https://hc-ping.com/<uuid>` (a free healthchecks.io check) so you're told if the NUC itself stops (design 11).
2. Create your sign-in, then import the station and its audio. Everything comes in as drafts:

   ```powershell
   cd C:\RBM
   .\rbm.exe user --config rbm.json --name Sam --role admin
   .\rbm.exe import --config rbm.json --station station.json --library "D:\Promo Audio Files"
   ```

   `station.json` comes from `tools/fixture_from_register.py`, run once on any PC with Python (design 18).
3. Open `http://10.0.1.5:8700` from an office PC. Confirm the deals and recordings, listening first.
4. Make the website's program guide match the studio whiteboard first. Then on **Programmes**, check the first read of the website's guide (it waits for you) and press **Apply these changes**. From then on the grid follows the website every hour. The feed address is `guideUrl` in `rbm.json`; the installer sets it to `https://www.rbm.org.au/wp-json/metaradio/v1/stationguide/?station=1`, and `-GuideUrl ""` turns the sync off.
5. Set up the programmes the website added (Good Morning Country and any others): studio, and whether they carry sponsorship. New programmes start without sponsorship.
6. Pair each studio. Each command writes that studio's `rbm.json`:

   ```powershell
   .\rbm.exe pair --config rbm.json --studio A --address 10.0.2.11:8710 --out studioA-rbm.json
   ```

   ```powershell
   .\rbm.exe pair --config rbm.json --studio B --address 10.0.2.12:8710 --out studioB-rbm.json
   ```

   Run both pairings before setting up either studio. Pairing doesn't change the shared studio key, so the two files match.

## 2. Each studio PC (Studio B first)

> **Studio B is on the management VLAN for now**, until a new Ethernet run separates it from the Dante devices. Set it up the same way, using its current address. The NUC and Studio B can reach each other, and Studio B can reach Studio A, but Studio A can't reach Studio B. So Studio B hears about Studio A's plays through the NUC (about 2 minutes) instead of directly (5 seconds). That's fine off air and for the Studio A pilot. **Move it to the presenter VLAN before Studio B carries sponsorship (stage 5)**: then pair it again with its new address (step 4 of part 1), copy the new file to it, and re-run `Install-RbmStudio.ps1` on both PCs so each one's `-PeerAddress` is right.

1. Copy `rbm.exe`, the three studio scripts, and that studio's paired file renamed to `rbm.json` into one folder on the PC.
2. Run:

   ```powershell
   .\Install-RbmStudio.ps1 -Studio B -NucAddress 10.0.1.5 -PeerAddress 10.0.2.11
   ```

   `-PeerAddress` is the *other* studio PC. The script asks for a password for the standard `Studio` account and makes it sign in automatically. See the script's opening comment for the full list of what it changes.

   - **If the PC already signs in to an account presenters use** (Studio B signs in to `RBM`), add `-StudioUser RBM`. The player then runs in that account and nothing else on the PC changes; it asks for that account's password for the automatic sign-in.
   - **If presenters use the PC for other things,** add `-Screen window` so the studio screen opens as a normal, maximised window rather than full screen. Other programs can go in front of it, but it can't be left minimised: the player restores it within two seconds.
   - The screen opens in Brave, Chrome or Edge, whichever is installed, in its own browser profile.
3. Turn off every sound output except the desk channel, especially the monitor's HDMI or DisplayPort audio. Otherwise Windows can switch to it, for example when a monitor is swapped, and breaks go to the monitor instead of air. In **Settings > System > Sound**, choose each extra output and select **Don't allow**. If one keeps coming back, disable its display audio device (for example "Intel Display Audio" or "NVIDIA High Definition Audio") in Device Manager, under **Sound, video and game controllers**.
4. Restart the PC. It should sign in as Studio and open the studio screen full screen.
5. Sign in as an administrator, using Switch user, and run:

   ```powershell
   C:\RBM\Test-RbmStudio.ps1 -Studio B -NucAddress 10.0.1.5
   ```

   Every line should say PASS. The "only one sound output" check lists the enabled outputs, and the sound check prints the default output's name: make sure it's the desk channel.
6. On the management pages, open **Players**. The studio should show as seen in the last minute, in **test mode**.

## 3. Off-air checks in Studio B (stage 3)

Keep the desk channel closed and the player in test mode. Check each item:

- [ ] A break plays and stops by itself. The countdown matches what you hear.
- [ ] STOP BREAK fades out without a click, and the stopped sponsors are still left to play. There's no skip button.
- [ ] A safety button pressed mid-break plays straight after the current item.
- [ ] The Automatic/Manual switch asks for confirmation, and the choice is remembered when the programme next airs.
- [ ] "Report a problem" reaches your phone within about two minutes.
- [ ] Unplug the network for 10 minutes: breaks still work, and the NUC alerts that the player is unreachable (only while a programme is scheduled in that studio). Plug it back in: the log catches up.
- [ ] Set the Windows volume to 50%: the screen says so within 30 seconds, and you get an alert.
- [ ] Plug in a headset so Windows switches output: you get an alert that the sound output changed. Unplug it, then re-run `Test-RbmStudio.ps1` and check "only one sound output" still passes.
- [ ] End the `rbm.exe` process in Task Manager: the player and screen come back within a few seconds. Do this 4 times in an hour and you get an alert.
- [ ] Close the studio screen (Alt+F4): it reopens within a few seconds, in its own window, not as a tab in anyone's Brave.
- [ ] Set the PC clock 3 minutes wrong: sync carries on, and you get one alert giving the difference.
- [ ] With both studios set up: play sponsorship in one, then open the other in the same clock hour. Its "Sponsorship this hour" includes the first studio's. While Studio B is on the management VLAN: from Studio B to Studio A this takes about 5 seconds, from Studio A to Studio B up to about 2 minutes.

Then set up Studio A the same way, and move to the pilot (stage 4) by switching Studio A to **On air** on the Players page.
