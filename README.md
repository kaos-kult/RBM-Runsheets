# rbm: RBM sponsorship and break system

Go implementation of the design in [`docs/DESIGN.md`](docs/DESIGN.md) (v4), which implements [`docs/REQUIREMENTS.md`](docs/REQUIREMENTS.md) (v16).

## Status: stages 1–3 built (rules, simulator, server, sync, management pages, studio player)

| Part | State |
|---|---|
| `internal/clock`, `model`, `plan`, `breaks`, `sim` | Time rules, data types, planner, break builder, simulator. Done, tested |
| `internal/store` | Server and player SQLite databases: history of every change, append-only hash-chained log. Done |
| `internal/link`, `internal/server`, `internal/notify` | Signed sync, plan bundles, relay, planning runs, miss reasons, alerts (ntfy and email), heartbeat, nightly and off-site backups. Done, tested end to end |
| `internal/audio` | MP3 and WAV decoding, duration, loudness (BS.1770-4 / EBU R128), peak, playback gain. Within 0.2 LU of ffmpeg on the real library |
| `internal/guide` | Keeps the programme grid in step with the website's MetaRadio program guide: names, days and times from the website; studio, sponsorship, mode and due rules kept here. Big or suspicious changes wait for a person (design 4.7). Tested, and checked against the real feed |
| `internal/importer` and `rbm import` | One-off import of the station with its real audio: hashes, durations, loudness. Everything comes in as a draft to confirm |
| `internal/web` | Management pages: this week, deals, recordings (upload, listen, confirm, weekly CNB/BMCC), programmes (grid, one-off changes, promo mode), plan heat map, log with notes and chain check, compliance view, sponsor report (print or CSV), weekly report, settings with history, players (test or on-air mode), users. Tested |
| `internal/player` | Studio player engine (breaks from the local plan, own log and the other studio's plays), gapless audio with stop and mid-break warnings, logging before each item plays, crash recovery, test mode, start-of-show card, promo mode, fault reports, and the studio screen. Tested, including under the race detector |
| `internal/link/peer.go` | Studio-to-studio exchange every 5 s, signed with the studio key |
| `internal/supervise` | Restarts the player worker and the kiosk browser if either stops |
| `deploy/windows` | `Install-RbmServer.ps1` (NUC), `Install-RbmStudio.ps1` (studio PCs: automatic sign-in, start-up tasks with no time limit, firewall, Defender, power, Windows Update, browser), `Set-StudioUserSettings.ps1` (no sounds, no notifications, volume 100% at every sign-in), `Test-RbmStudio.ps1` (PASS/FAIL checklist) and `WINDOWS-SETUP.md`. Parse-checked, linted for Windows PowerShell 5.1, and the config-writing parts tested on a Mac. **The Windows-only steps haven't run on Windows yet** |
| `internal/winaudio` and `rbm audio-check` | Default output's name, volume and mute through Windows Core Audio. The player checks every 30 s, shows a warning and alerts you. Compiles for Windows; **not yet run on Windows** |
| `docs/RUNBOOK.md` | Where things are, what each alert means, upgrades, restoring the NUC, weekly checks |
| `docs/how-to-take-a-break.html` | One-page presenter card for each studio. Open it in a browser and print on A4 |
| `internal/web/templates/help.html` | "Managing sponsorship", the guide for station management. It is the Help page in the management pages and prints cleanly |
| Daily log files | `C:\RBM\logs\<role>-<date>.log`, kept 30 days |

Dependencies: `modernc.org/sqlite` (embedded SQLite), `github.com/hajimehoshi/go-mp3` (MP3 decoding) and `github.com/ebitengine/oto/v3` (sound output). All are pure Go on Windows: `GOOS=windows go build` gives a 23 MB `rbm.exe` with nothing else to install.

## Commands

Set up the NUC, pair a studio and run both. First the one-off import of today's station and its audio, which brings everything in as drafts:

```bash
rbm import --config rbm.json --station testdata/station.json --library "../Promo Audio Files 11 11 2026 - Copy"
```

Then create the first sign-in for the management pages. It asks for the password:

```bash
rbm user --config rbm.json --name Sam --role admin
```

```bash
rbm pair --config rbm.json --studio A --address 10.0.2.11:8710 > studioA-rbm.json
```

```bash
rbm server --config rbm.json
```

```bash
rbm player --config rbm.json
```

A new player starts in **test mode** (design 6.4). The server's `rbm.json` looks like this:

```json
{"role": "server", "server": {"listen": "10.0.1.5:8700", "offsiteBackupDir": "\\\\nas\\rbm-backup",
  "notify": {"ntfyTopic": "rbm-<long random string>", "smtpHost": "", "heartbeatUrl": "https://hc-ping.com/<uuid>"}}}
```


The tests:

```bash
go test ./...
```

Simulate two weeks on the sample station, with presenter behaviour flags (add `--station testdata/station.json` to use the real data, if you have it):

```bash
go run ./cmd/rbm simulate --weeks 2 --miss 0.10 --seed 1
```

Rebuild the station data from the provisional register, then the public sample from it:

```bash
cd ../rbm-scheduler && python3 ../rbm/tools/fixture_from_register.py Register.xlsx ../rbm/testdata/station.json
```

```bash
python3 tools/anonymise_station.py
```

**Station data is in two files:**
- `testdata/station.json` is the real data, built from the register that was seeded from the real 2026 run sheets and promo library. It names the sponsors and their quotas, so it's **git-ignored and never published**. Use it for the real import.
- `testdata/station-sample.json` is the public sample that tests and the simulator use. It's the same station, but each sponsor is renamed "Sponsor" plus its deal ID (for example "Sponsor C01"), and their recordings' titles and file names to match. The script refuses to write it if any sponsor's name is left (programme names, which are public, may still mention one).

Both have:
- 51 programmes
- 19 active deals at their recent weekly levels
- 173 recordings
- 70 due rules taken from each programme's latest sheet

The weekly CNB and BMCC recordings have their validity dates removed so any week can be simulated. BMCC notices are not counted (R13a). Until management decides, the "undecided" sponsors (a charity and the markets) are counted toward the limit.

## Tests

- **Server and sync, end to end:** a real server syncs two in-process studio players over HTTP.
  - A full cycle delivers the plan and audio, collects plays and acknowledgements, marks the allotment played, relays the play to the other studio, and never stores a record twice. The log chain verifies.
  - Requests signed with the wrong key, and replayed requests, are refused.
  - A studio clock 3 min 10 s fast doesn't stop sync. You get one alert per day giving the actual difference.
  - A plan is never sent, or accepted, while any of its audio is missing.
  - Altered or out-of-sequence log records are refused.
  - An unreachable studio raises one alert, and none when no programme is scheduled there.
  - A presenter's promo-mode change reaches the other studio's plan.
  - Backups and the off-site copy are written, and the backup database opens and loads.

- **Break builder:**
  - Contracted spots are never pushed out by older Filler spots.
  - Hour limits hold, and a spot crossing the hour is split exactly.
  - Show-start items and openers always go in, and raise the slider's minimum.
  - Notices that don't fit are reported.
  - Items air in the order of today's sheets.
  - Competitors are kept apart.
  - Promos snap to the chosen length.
  - Manual mode adds no IDs, and only the hour's required promo.
- **Builder random test (3,000 breaks):**
  - no hour goes over the working target because of a break;
  - nothing goes over 300 s;
  - no spot is filled twice;
  - no break runs longer than chosen.
- **Planner:**
  - no hour is planned over the target;
  - weekly quotas are met;
  - hour restrictions and required programmes are respected;
  - the plan is deterministic and stable on re-runs;
  - the current hour is never changed;
  - missed spots are made up before their deadline, keeping their original week;
  - programmes that run past midnight are handled.
- **Time:** broadcast days start at 05:00, and both daylight-saving changes in 2026 are handled. This test found and fixed a bug in the repeated hour.

## Simulation results (30 Nov to 13 Dec 2026, real grid and deals)

Presenter behaviour assumed:
- programmes skip the system as set by `--miss`
- 0–3 breaks an hour (5% of hours have none)
- 15% of breaks are shortened to 60% of the suggested length, and 15% are lengthened by 90 s
- 5% of breaks are stopped part-way
- 10% of presenters leave show-start items until their first break

| Run | Busiest hour | Hours over 270 s / 300 s | Target delivered | Filler delivered |
|---|---|---|---|---|
| 5% missed, seed 1 | 4:29 | 0 / 0 | 98.5% | 98.9% |
| 5% missed, seed 2 | 4:29 | 0 / 0 | 99.3% | 95.5% |
| 5% missed, seed 3 | 4:29 | 0 / 0 | 99.2% | 97.7% |
| **10% missed (design pass criterion)** | 4:29 | 0 / 0 | **98.4%** | 96.6% |
| 10% missed, Sponsor C01 allowed 2 per hour | 4:29 | 0 / 0 | 98.5% | 97.7% |

BMCC notices are not counted toward the limit, as on past sheets (decided 27 Nov 2026, requirement R13a).

**Finding for management.** Sponsor C01 is the sponsor most often short. In the 10% run it accounted for 13 of the 17 undelivered Target and Filler plays. Its 55 plays a week need about 64% of all programme hours, so missed spots have few free hours to be made up in. Allowing two plays per hour only reduces its gap from 13 to 8. Confirming its real contracted quota matters more.

The first simulation run also found a bug: due items whose recording counts toward the limit were treated as uncounted, which let 8 hours go over 300 s. Counted due items now have to fit the hour's limit in both the builder and the planner. That case still matters, for example if management ever makes a notice count.
