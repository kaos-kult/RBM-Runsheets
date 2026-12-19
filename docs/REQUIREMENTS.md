# RBM sponsorship and break system: requirements (v16, agreed for build)

Radio Blue Mountains 89.1 FM · v16, 27 November 2026 · agreed for build

> **Public copy.** Sponsors are anonymised as "Sponsor" plus their deal ID (for example "Sponsor C02"), and deals are described without naming them. The station keeps a private copy with the names.

**Goal:** remove the run-sheet work from management and presenters entirely.
- **Management** enters each deal and uploads its audio once.
- **Presenters** press one button when they want a break.
- **The system** decides what plays, enforces the 5-minute limit, logs every play as proof, keeps each sponsor on quota when shows or breaks are missed, and reports shortfalls to management.

This replaces the earlier plan, which still printed run sheets. Requirements are numbered so each can be confirmed, changed or struck. Items marked **[Confirm]** are my proposals that you haven't agreed yet.

---

## 1. What the system replaces (today's process, from the 2026 files)

| Today | Who | Replaced by |
|---|---|---|
| Copying about 50 run sheets forward each week and editing sponsor rows by hand | Management | Automatic weekly plan from the deals (R20–R27) |
| Looking up track numbers (about 14% of current rows point to a wrong or missing file) | Management | Recordings chosen by the system; no numbers (R30–R33) |
| Typing durations and checking the 5-minute limit by eye (18% of durations mis-entered; some hours over 300 s) | Management | Durations read from the files; limit enforced per clock hour (R10–R13) |
| Colour-coding rows and putting durations in the RBM, Spons or CSA column (about 15 mistyped rows in 29 recent sheets) | Management | Category set once per recording (R31) |
| Numbered USB folder with Fill and "999 – Do Not Play" files; copying it to the studio PCs | Management | Studio players sync automatically (R40–R44) |
| Finding the sheet, locating each file in VLC, stopping VLC running on | Presenter | One break button (R1–R9) |
| Ticking and signing the paper sheet as proof | Presenter | Automatic play log (R50–R54) |

**Rules carried over unchanged from the current sheets:**
- **Counted (black text, Spons column):** paid sponsors, government and education, in-kind, a charity campaign.
- **Not counted:**
  - green text, RBM column: station IDs, programme promos, Acknowledgement of Country
  - blue text, CSA column: Community Noticeboard, BMCC notices, Join RBM
  - red text, CSA column: CBAA Codes of Practice, content warnings

---

## 2. Presenter: the break button (studio player)

- **R1.** The studio screen shows the current programme and clock hour. It also shows how much counted sponsorship has played this hour against the limit, and how much sponsorship is still left to play this hour.
- **R2.** The presenter sets the break length with a **slider** (decided), from about 30 seconds to about 10 minutes (a management setting, R28). Breaks may run past 5 minutes: only counted sponsorship is limited (R10). While dragging, the screen previews exactly what will play and the total time, snapping to whole items. The slider starts where it would clear what is left to play this hour.
- **R3.** The system fills the break, then plays it straight through and stops. Nothing plays after the break, and nothing starts on its own.
- **R4.** The system fills each break in this order:
  1. **Sponsorship left to play this hour**, longest-waiting first, within the hour's remaining counted time.
  2. **Station and community items due**, which don't count toward the limit. For example, content warnings, the Codes of Practice and Acknowledgement of Country open the programmes that carry them today, and the Community Noticeboard plays once per programme. If the first programme of the day doesn't go ahead, its Acknowledgement of Country moves to the next programme that airs.
  3. **Promos**, depending on the programme's promo mode (R4a): the programme's own in-show ID, and promos for other programmes to fill the rest of the length chosen. Promos don't count toward the limit, so a longer break never means more sponsorship than the limit allows.
- **R4a.** **Promo mode is the presenter's setting, remembered per programme** (decided). It is saved for that programme and applies next time the programme is on air, in either studio. There are two modes:
    - **Automatic:** every break also opens with a station ID and closes with the show's own ID, leading back into the show (decided 28 Nov 2026), with promos for other programmes to fill the chosen length. Station IDs come from a pool management ticks (R6b).
    - **Manual:** breaks hold sponsorship, items that are due, and the hour's required promos for other programmes. The presenter plays the show's and station IDs from the buttons.

    **Promos for other programmes are required in both modes** (decided 1 Dec 2026): at least one an hour (a management setting, 1–6). Breaks include them until the hour's minimum has aired, in either studio; promos played from the buttons count toward it. In Automatic, breaks then fill up with more promos as before.

    The instant buttons (R6) are on screen in **both** modes, so a presenter in Automatic can still play their own ID between tracks.
- **R4b.** **Repeats.** Station IDs and programme IDs may play more than once an hour (decided). Playing one from a button doesn't stop an automatic break from including one too. By default, promos for other programmes aren't repeated within 60 minutes (a management setting, R28). If the pool runs out, the break comes out shorter, and the preview shows this.
- **R4c.** New programmes start in **Automatic** (decided; a management setting, R28).
- **R4d.** The mode switch is **on the main studio screen**, next to the break control, as a two-way switch: Automatic / Manual. It is never inside a settings menu (decided). Changing it takes effect from the next break.
- **R4e.** **The mode must be obvious to every presenter, including those least used to computers** (decided):
    - **Plain words, always visible.** The current mode is stated in a sentence, not just a label, for example "AUTOMATIC – breaks include station and show IDs, and promos" or "MANUAL – breaks are sponsors, notices and the hour's promo; play your IDs yourself".
    - **Colour plus words.** Each mode has its own colour across the whole screen edge, and the break button carries the same colour and wording. Colour is never the only signal.
    - **In the preview.** Every break preview lists what it will play, with IDs and promos marked, so a presenter can see the mode's effect before pressing play.
    - **At the start of each show.** When a programme comes on air, the screen shows a large notice of its mode that stays until the presenter taps OK.
    - **On every change.** Switching modes needs one confirming tap, with a sentence explaining what will change.
    - **Readable at a distance.** Large, high-contrast text, and no small icons that need explaining.
- **R4f.** How automatic promos are chosen:
    - favour shows airing in the next day or two;
    - never promote the show that is on air;
    - spread exposure evenly across programmes.

    Today 91% of these promos advertise another show, and they are picked by hand. Management uploads each promo with the programme it is for; nothing else is needed.
- **R4g.** Within a break, items go to air in this order: show-start items and openers, then a station ID, then notices, then sponsors as one run, then promos for other programmes, and last the show's own ID, leading back into the show (decided 28 Nov 2026; previously the own ID came first).
- **R4h.** **Content warnings and the Codes of Practice play at the start of the show**, not in the first break, because the first break may be well into an explicit programme. The start-of-show card offers them as its main button. If one hasn't played 5 minutes in, an amber reminder with a play button appears. An item played this way isn't repeated in a break.
- **R5.** Before playing, the screen shows the break's contents and total length. The presenter can **stop** the break with **Emergency stop** (decided 19 Dec 2026: presenters were using Stop to end every break instead of choosing its length). It must be held for 2 seconds, and a tap only explains that it is for emergencies and that a break ends by itself. The first hold lets the item on air finish; holding again cuts at once. An item stopped before it ends is logged as not played in full and stays on the list to play, unless it was stopped in its last 3 seconds (and 90% heard), when it went to air and counts. Every stop is logged (`break_stopped`) and shown on This week and in the weekly report, per programme. There is **no skip button** (decided): skipping a sponsor part-way would use up seconds of the hour's limit without delivering the play. A faulty item is handled by stopping and reporting a problem.
- **R5a.** **Big countdown during a break** (decided). While a break plays, the screen is dominated by a large countdown to the end of the break, readable from across the studio. It also shows:
    - what is playing now and what comes next;
    - the time left in the current item, in smaller text.

    In the last 10 seconds the countdown changes colour and grows, so the presenter is ready to open the mic. Colour is never the only signal. The countdown is the time left in the whole break; the current item's time left is shown smaller beside it.
- **R6.** Instant buttons for items played on demand, outside the break logic. The always-visible row of content warnings, the song language warning and Total Fire Ban is labelled **"Play now"**, and **"Play next"** during a break, saying exactly what pressing one does (decided). "Report a problem" sits in the top bar, apart from them, so it can't be mistaken for a warning. **The safety buttons stay active during a break:** pressing one plays it straight after the current item. Nothing ever covers them.
  All are always on screen, in both promo modes:
  - **the current show's own IDs**, so a presenter can drop one in between tracks. The buttons change automatically with whatever programme is on air.
  - station IDs
  - promos for other programmes, as a panel
  - content warnings
  - Total Fire Ban (female and male voice)
  - the song language warning
- **R6a.** Instant-button items never count toward the 5-minute limit, and each one is logged like any other play. Station and programme IDs may repeat within an hour; promos for other programmes don't (R4b).
- **R6b.** **Station IDs in breaks.** Management ticks which station IDs may open a break ("Use in breaks as a station ID" on the recording). Only all-year IDs of 20 seconds or less belong there, not seasonal, event or one show's IDs. On import, the plain ones ("You're listening to RBM" and similar) are ticked as a starting point. Breaks rotate through the pool, least played first.
- **R7.** The "left this hour" line turns amber late in the hour. Anything still unplayed carries over to later hours (R24) and appears in the management report (R60).
- **R8.** There is no paper sheet and no file browsing. Presenters never need to know file names or numbers.
- **R9.** The screen is usable at a glance mid-show: readable from a seated position, and operated by **mouse** (decided) with large, well-spaced buttons. It runs as a kiosk.

## 3. The 5-minute limit

- **R10.** Counted sponsorship can never exceed **300 s in any clock hour**. The limit covers **counted sponsorship only** (decided). IDs, promos, the Community Noticeboard and other uncounted items don't count, so a break or an hour can carry more than 5 minutes in total. A sponsorship spot stopped part-way still counts the seconds it played toward the limit, though not toward the sponsor's quota.
    - When a break reaches the hour's sponsorship limit, no further sponsorship goes in. The rest of the chosen length is filled with uncounted items (in Automatic mode) or left shorter. The preview shows which.
- **R11.** The working target is set below 300 s (proposed 270 s) to leave a margin. The hard limit stays 300 s.
- **R12.** When a programme changes on the half hour, the clock hour is shared and counted across both programmes.
- **R13.** Whether an item counts is set **per recording** by its category, never by the presenter. Durations come from the audio file itself.
- **R13a.** **BMCC notices don't count toward the limit** (decided 27 November 2026). This matches past practice: 215 of 221 BMCC rows on the 2026 run sheets were entered as community announcements, outside the sponsorship total; the other 6 were typing slips. If Council ever pays or gives consideration for them, management changes their category and they count.

## 4. Management: deals and automatic quota keeping

- **R20.** Management enters each deal once on a web page:
  - sponsor
  - category (and so whether it counts)
  - plays per week, or a total over a period
  - start and end dates
  - recordings
  - any restrictions (particular programmes, evenings only)
- **R21.** Recurring patterns already in use are supported:
  - market promotions only in the week before each event
  - a sponsor on the show named after it
  - a sponsor limited to certain programmes
  - a sponsor on one programme only
- **R22.** From the deals, the system plans each week's quota per sponsor and spreads it across programmes, days and hours in the programme grid. No hour is planned over the working target.
- **R22a.** **The programme grid comes from the website** (decided 28 Nov 2026). Names, days and times are read from the station website's program guide (MetaRadio), so the grid is kept in one place for the website, the logger and this system. Studio, sponsorship, promo mode and due rules stay in this system. Big or suspicious changes wait for management to confirm. The studio whiteboard remains the true grid; management keeps the website matching it.
- **R23.** Versions of a spot (for example female and male voices) rotate automatically. The right date variant is chosen for each broadcast day ("this week", "tomorrow", "this morning").
- **R24.** **Self-correction.** When spots go unplayed, the system re-plans the rest of the deal's period to recover them in later hours with spare capacity. This covers a programme that doesn't go ahead, too few breaks taken, or breaks stopped early.
- **R25.** If a quota can't be recovered by the end of its period, it is reported to management with the reason (R60). Nothing is dropped silently.
- **R26.** Management can record one-off programme changes (cancelled, special broadcast) on the web page. Missed programmes are also detected automatically when no breaks are taken.
- **R27.** Management's routine work is limited to:
  - entering new deals
  - uploading new recordings
  - uploading the weekly Community Noticeboard and BMCC recordings
  - reading the weekly report

- **R28.** **Management settings.** Almost every rule is a setting management can change on the web page, with these starting values **[Confirm]**:

    | Setting | Starting value |
    |---|---|
    | Working target per clock hour | 270 s (can be set anywhere up to the 300 s limit, never above) |
    | Which categories count toward the limit | As management decides (section 11) |
    | Contracted deals and priority when capacity runs short | As management decides |
    | Recovery period for unplayed spots | At least 48 hours, rolling into the next week if needed. Weeks run Monday 05:00 to Monday 05:00 |
    | Promos for other programmes: repeat gap | 60 minutes (0 allows repeats) |
    | Featured promos | None. A promo can be marked to play more often, e.g. for a special broadcast |
    | Promo look-ahead | Shows airing in the next 2 days |
    | Station and programme IDs | May repeat within an hour |
    | Promo mode for new programmes | Automatic |
    | Presenters' promo mode per programme | Set by presenters on the studio screen. Management can see it and reset it. |
    | Items due in breaks | As on today's run sheets: content warnings on 4 late programmes, Codes of Practice on 4, Acknowledgement or Welcome to Country on 17, CNB on 51 of 61, BMCC on weekday breakfasts. Rules can be added or edited. |
    | Break slider range | 30 s to 10 min |
    | "Left this hour" turns amber | In the last 15 minutes of the hour |
    | Capacity early warning | At 90% of the week's capacity |
    | CNB and BMCC upload reminder | Wednesday for the following week |
    | Who is notified of faults | You, by **ntfy**, and by email too if an SMTP relay is configured (decided) |

    Changes reach the studio players on the server's next visit (about a minute), and no restart is needed. Every settings change is recorded with who made it and when.
- **R29.** **Fixed safeguards, not settings.** These protect the licence and the proof of broadcast:
    - counted sponsorship never exceeds 300 s in a clock hour;
    - every play is logged, and the log can't be edited (corrections are added as notes);
    - whether an item counts is decided by its category, never by the presenter;
    - the safety buttons (content warnings, Total Fire Ban, song language warning) are always on screen and usable, even during a break;
    - plays made in test mode never count (R48).
    - a break stops when it ends, and nothing plays on its own;
    - a player only accepts the station's server.

## 5. Recordings

- **R30.** New recordings are **uploaded on the management web page** (decided). Each upload records what the recording is for (deal, station, community or compliance) and any valid-from and valid-to dates.
- **R31.** The category set at upload decides colour, counting and reporting everywhere. It replaces the manual colour coding.
- **R32.** On upload, the system measures each file's duration and evens out its loudness. Current library files range from −24.9 to −11.3 LUFS. The original file is kept.
- **R33.** The weekly Community Noticeboard and BMCC recordings replace the previous week's automatically from their valid dates. If a week's recording hasn't been uploaded by a set day, management is warned.

## 6. Studios and reliability

- **R40.** There are two studios, each with one PC feeding a desk channel. Studio A carries about 99% of programmes. Both run the player, and either can be live.
- **R41.** The player runs on Windows now and on a Linux kiosk later. VLC is not required.
- **R41a.** Each studio PC feeds the desk through **its own sound output** (decided). It is the PC's only sound output, so the player plays to the default output (decided). Nothing in the system touches Dante or the AEQ configuration.
- **R42.** The central system runs on a **small always-on PC at the station** (decided). Management uses it from a browser on an office computer on the management VLAN, or remotely over the station's WireGuard connection to the same VLAN (decided). The management pages are reachable only from the management VLAN; nothing is exposed to the presenter VLAN or the internet.
    - **Where it runs:** start on the remote-access NUC, which runs **Windows 11** (decided), then move to a procured machine. It is built as one self-contained service (app, database and audio folder), so moving it is copy and restart.
    - **Not on the logger** (decided): the logger stays dedicated to recording. A fault in this system must never be able to affect it.
- **R42a.** **Network.** The studio PCs are on the presenter VLAN. Dante, the AEQ desk configuration and all other infrastructure are on the management VLAN. The management VLAN can reach into the presenter VLAN; the presenter VLAN cannot reach back (decided).
    - **The server reaches out to the players.** On a schedule (proposed every minute) the server on the NUC connects to each studio player. It sends new plans and audio, and collects play logs and fault reports.
    - **Players never connect to the management VLAN.** No network firewall change is needed, and the isolation stays as it is.
    - **The two studio players talk to each other directly** on the presenter VLAN, every few seconds, to share the hour's sponsorship total. The two-studio safeguard therefore works even when the NUC is down. This needs one extra Windows Firewall rule on each studio PC.
    - **The player only accepts the station's server.** Its listening port authenticates the server, for example with a shared key or a certificate, so nothing else on the presenter VLAN can load audio or plans onto it.
- **R43.** Each player keeps several days of plans and audio locally. **A show never depends on the network.** Play logs stay on the player until the server has collected and confirmed them.
- **R44.** New plans and audio reach the players automatically. An update never interrupts a break in progress.
- **R45.** **No fallback** (decided). If the player fails, presenters report it and it is fixed. Spots missed during the outage are recovered later where capacity allows (R24).
- **R46.** **(Decided)** A "Report a problem" button on the player records the time. The server picks the report up on its next visit (about a minute later) and notifies you by ntfy, and by email if configured. Missed spots are then attributed to the fault in the management report, not to the programme. If the server can't reach a player **while a programme is scheduled in its studio**, you are notified as well, so a switched-off Studio B doesn't raise constant alerts. The server also sends a heartbeat to an external check, so you're alerted if the NUC itself goes down.
- **R47.** Upkeep is by you (decided). The service must keep its own backups (database and audio) and need no routine maintenance. **A copy off the NUC is required**, and the runbook includes a quarterly restore test.
- **R48.** **Test mode.** Each studio player can be put in an off-air test mode, set by you. In test mode the screen says so plainly, and nothing played counts toward quotas, the hourly limit or any report. It is for off-air testing, presenter training and pre-recording.
- **R49.** The studio PCs are set up so Windows can't interrupt a show: no restarts or system sounds during programmes, no sleep, automatic sign-in, and a player that restarts itself and its screen if they close.

## 7. Proof of broadcast and reporting

- **R50.** Every item played is logged automatically. Each entry records the date, time started and finished, studio, programme, recording, length, whether it played to the end, and whether it counts.
- **R51.** The log is the station's proof of broadcast. It cannot be edited; corrections are added as notes.
- **R52.** Per-sponsor reports (CSV, and a printable page the browser saves as PDF, for any date range) are generated on demand. **Management sends them** to sponsors (decided).
- **R53.** Hourly compliance view: counted seconds per clock hour, from the log, for any period. This is what the station would show ACMA.
- **R54.** Presenters are **not identified** (decided). Reports name the programme and time only.

## 8. Management reporting

- **R60.** A weekly report covers:
  - plays delivered against quota, per sponsor
  - spots carried over and recovered
  - quotas at risk or missed, with reasons
  - programmes where planned spots were not played (programme and time, no presenter name)
  - notices and openers that didn't play (for example a CNB that never fitted), with the reason
  - capacity used
  - recordings due to expire
- **R61.** Warnings appear in advance when committed plays approach the week's capacity (about 90%). The station is close to this now.

## 9. Lightweight and portable (decided)

- **N0.** Written in **Go** (decided): one file per operating system, with the database embedded in the program, and audio decoding and playback built in.

- **N1.** **One program, two roles.** The same program runs as the server on the NUC or as the player in a studio. Nothing else needs installing: no runtime, no database server, no web server, no container platform.
- **N2.** It runs unchanged on Windows and Linux. A studio PC moving to a Linux kiosk only needs the Linux copy of the program.
- **N3.** **Everything is in one folder:** the program, one settings file, an embedded database file, and the audio. Backing up means copying the folder, and moving to a new machine means copying the folder and starting the program.
- **N4.** It is light enough for the NUC to run alongside its current job: it should use little memory and next to no CPU when idle.
- **N5.** The user interfaces are web pages served by the program itself:
    - management uses any browser;
    - the studio screen is a browser in kiosk mode, pointed at the player on the same PC.
- **N6.** Few moving parts. Each dependency must be justified, and the build must be reproducible from the source so it can be maintained by one person.

## 10. Not in this version (design must allow later)

- **R70.** Playing spots automatically in **unpresented hours** (overnight or automated music). This is not needed now, but the design must allow it (decided).
- **R71.** Not included: automatic emailing of sponsor reports, presenter sign-in, text-to-speech, and music scheduling.

---

## 11. Still to decide

All the questions that blocked design are answered. What remains doesn't block design:

**Management's to decide, entered as settings and data once the system exists:**
1. Which categories count toward the limit: a charity campaign, market promotions, in-kind arrangements. (BMCC notices are decided: not counted, as on past sheets, R13a.)
2. Which deals are contracted. When there isn't enough capacity, which sponsors get priority?
3. The working target (proposed 270 s) and the recovery period: how long unplayed spots may be carried before they count as missed.
4. ~~The true end times of Drum N Bass and Shiny Side Up, and the full current programme grid.~~ Answered 28 Nov 2026: the studio whiteboard is the true grid (Drum and Bass 6:30–10 pm Saturday, Shiny Side Up 8–10 pm Sunday), and the website guide is kept to match it (R22a).
