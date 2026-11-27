# RBM runbook

For the maintainer. Set-up is in `deploy/windows/WINDOWS-SETUP.md`; how it works is in `docs/DESIGN.md`.

## Where things are

| | NUC | Studio PC |
|---|---|---|
| Program | `C:\RBM\rbm.exe` | `C:\RBM\rbm.exe` |
| Settings | `C:\RBM\rbm.json` | `C:\RBM\rbm.json` (from `rbm pair`) |
| Data | `C:\RBM\data\rbm.db`, `data\audio\` | `C:\RBM\data\player.db`, `data\audio\` |
| Backups | `C:\RBM\data\backups\` (14 daily, 8 weekly) and the off-site folder | – (everything that matters is on the NUC) |
| Logs (30 days) | `C:\RBM\logs\server-<date>.log` | `C:\RBM\logs\player-…`, `supervisor-…`, `studio-settings.log` |
| Runs as | task "RBM Server", account `rbm-svc`, at start-up | task "RBM Studio Player", account `Studio`, at sign-in |

## Alerts and what to do

| Alert | First thing to check |
|---|---|
| Studio X player unreachable | Is the PC on and signed in as Studio? Is the network cable in? Look at the player log. |
| Fault reported in Studio X | Call the presenter. The fault is noted against that time, so missed spots aren't blamed on the programme. |
| Studio X clock is … fast/slow | Run `w32tm /resync` on the studio PC and check its time source. Sync keeps working meanwhile. |
| Sound output changed / Windows volume changed | Someone plugged something in or touched the volume. Set the desk channel back as the default output, at 100% and unmuted. |
| Player keeps restarting | Read `player-<date>.log`. A corrupt `player.db` is the usual cause: stop the task, rename the `data` folder, and start it again. The NUC re-sends the plan and audio. |
| Log doesn't match (chain) | Don't delete anything. Collection from that player is paused. Compare `player.db` with the NUC's log, and investigate before going on. |
| Nightly backup failed / No off-site backup | Check that `rbm-svc` can still write to the off-site folder. |
| Heartbeat stopped (from healthchecks.io) | The NUC or the server is down. Remote in and check Task Scheduler > RBM Server. |

## Upgrading

1. Build the new `rbm.exe` and copy it to the NUC.
2. Stop the server, swap the program, start it again:

   ```powershell
   Stop-ScheduledTask "RBM Server"
   ```

   ```powershell
   Copy-Item rbm.exe C:\RBM\rbm.exe -Force; Unblock-File C:\RBM\rbm.exe
   ```

   ```powershell
   Start-ScheduledTask "RBM Server"
   ```

   Database changes run automatically on start-up.
3. Upgrade each studio PC in a quiet hour: run `Install-RbmStudio.ps1` again from a folder holding the new `rbm.exe`. It stops the player, swaps the program and keeps the data. Then sign the Studio account out and back in, or restart the PC. Otherwise Task Scheduler restarts the player by itself within about a minute.
4. The Players page shows each player's version.

## Restoring the NUC

1. Install as on a new NUC (`Install-RbmServer.ps1`), then stop the task.
2. Copy the newest `rbm-<date>.db` from the off-site `backups\` to `C:\RBM\data\rbm.db`.
3. Copy the off-site `audio\` folder to `C:\RBM\data\audio\`.
4. Start the task. Players carry on: the request counter is time-based, so an older database doesn't lock them out.
5. Plays made since the backup are still on the studio PCs. The NUC collects them on its next visit.

**Quarterly restore test:** restore last night's copy to a spare folder, then start it on a different port:

```powershell
.\rbm.exe server --config test.json
```

Use a `test.json` whose `dataDir` is the spare folder and whose `listen` is a different port. Check that this week's plays and deals are there.

## Weekly checks (5 minutes)

- **This week page:** no red items; CNB and BMCC recordings uploaded for next week.
- **Players page:** both players seen recently, with the right mode.
- **Compliance page:** no hour over the working target.
- **Weekly report:** look at "Why spots were missed" and "Notices not played".
