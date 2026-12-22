# RBM sponsorship and break system: design (v4, for review)

Radio Blue Mountains 89.1 FM · v4, 27 November 2026 · implements [`REQUIREMENTS.md`](REQUIREMENTS.md) v16

> **Public copy.** Sponsors are anonymised as "Sponsor" plus their deal ID (for example "Sponsor C02"), and deals are described without naming them. The station keeps a private copy with the names.

**In one paragraph.** One Go program runs in two roles.
- **Server**, on the NUC on the management VLAN. It holds the deals, recordings and programme grid, and plans every clock hour's sponsorship. Once a minute it reaches into the presenter VLAN to update each studio player and collect what was played.
- **Player**, on each studio PC. It works entirely from local copies. When a presenter asks for a break, it builds the break from what is left to play this hour, keeps counted sponsorship under the limit, plays it with a big countdown, stops, and logs every item.

The server re-plans as plays come in, so missed spots move to later hours. Its web pages give management deals, uploads, reports and settings. Presenters see one screen with a slider, a break button, a mode switch and instant buttons.

---

## 1. Shape of the system

```
 MANAGEMENT VLAN                                        PRESENTER VLAN (cannot reach back)
┌───────────────────────────────────────────┐          ┌──────────────────────────────────────┐
│ NUC: rbm server                           │          │ Studio A PC: rbm player               │
│  ├ planner (quota → plays per clock hour)  │  every   │  ├ local copy: plan, audio, settings  │
│  ├ management web pages  :8700 ◄─ office  │  minute  │  ├ break builder + audio engine       │
│  │    PC / WireGuard users                │ ───────► │  ├ play log (append-only)             │
│  ├ sync client ───────────────────────────┼──HTTP───►│  ├ sync endpoint :8710 (HMAC-signed)  │
│  ├ play log (master), reports, backups    │  signed  │  └ studio screen 127.0.0.1:8711 ◄─ kiosk browser
│  └ alerts: ntfy (+ SMTP if configured)    │          │        sound output ─► desk channel   │
│                                           │ ───────► │ Studio B PC: rbm player (same)        │
└───────────────────────────────────────────┘          └──────────────────────────────────────┘
```

**Roles.**
- **Server** (`rbm server`): the source of truth for deals, recordings, programmes, settings and the master play log.
- **Player** (`rbm player`): the source of truth for what actually played, and for each programme's promo mode when a presenter changes it. It never needs the server during a show (R43).

**Direction of traffic (R42a).**
- Between the two VLANs, only the server opens connections. The players just answer.
- On the presenter VLAN, the two studio players also exchange the hour's sponsorship totals directly every 5 seconds (7.4).
- The studio screen listens on `127.0.0.1` only, so nothing on the presenter VLAN can reach it.
- The sync port only accepts requests signed with that player's key (R29).

---

## 2. Core ideas

| Term | Meaning |
|---|---|
| **Category** | What a recording is and whether it counts toward the limit: Paid, Government, In-kind, Undecided sponsorship, Station ID, Programme ID, Programme promo, Community, Safety. **Counting is a property of the category**, set by management (R13, R31, R29). |
| **Deal** | One sponsor agreement: quota (per week, or a total over a period), dates, obligation (Contracted / Target / Filler), priority, restrictions, recordings. |
| **Slot** | One clock hour of one programme on one date (e.g. Sun 29 Nov, 08:00, The Sunday View). If a programme changes at half past, two programmes share the clock hour, and they **share the hour's counted capacity** (R12). |
| **Allotment** | "One play of deal X is planned for slot S". The planner creates allotments; plays satisfy them. Each has a *waiting-since* time, so the one waiting longest goes first (R4). |
| **Due rule** | A rule that makes an uncounted item due in a programme: which item (a recording, or a group such as CNB), which programmes, which hour, how often, and how firmly. **Show-start items** (content warning, Codes of Practice) play at the very start of the programme. **Openers** (Acknowledgement or Welcome to Country) always go in the programme's first break. **Notices** (CNB, BMCC) play in a break of their own, with nothing before or after them (decided 19 Dec 2026). A rule can **carry forward** to the next programme that airs if its own programme doesn't go ahead. The starting rules are taken from today's sheets (section 18). |
| **Break** | One press of the break button: a list of items, fixed when the presenter presses Start. |
| **Play** | One item that went to air, logged with start and end, whether it played fully, and whether it counts (R50). |

The system has two loops:
1. **Plan loop** (server, every minute): deals + grid + plays so far → allotments for the coming days.
2. **Break loop** (player, every button press): this hour's allotments − what already played this hour → a break.

Neither loop needs the other at the moment it runs. If the server is offline, a player keeps using the plan it has for up to 7 days.

---

## 3. Data model (server SQLite database)

All times are stored as UTC instants. Clock hours are worked out in `Australia/Sydney` time (section 13).

| Table | Key columns |
|---|---|
| `category` | id, name, kind (sponsorship / station_id / programme_id / programme_promo / community / safety), **counts** (bool), colour |
| `sponsor` | id, name, **competitor_group** (e.g. "hardware"; sponsors in the same group are never back to back), contact, notes |
| `deal` | id, sponsor_id, name, category_id, obligation, priority, quota_kind (week / total), quota, start_date, end_date, status (draft / active / paused / ended), max_per_hour, max_per_programme, allowed_programmes, excluded_programmes, allowed_hours, required_programmes, event_dates, lead_days, booking_ref, notes |
| `recording` | id, **sha256** (also the audio file name), original_name, category_id, deal_id?, programme_id? (for programme IDs and promos), title, voice, variant (event week / day before / event day / weekly), valid_from, valid_to, duration_ms, lufs, gain_db, peak_dbfs, weight, featured_weight, **break_id** (station IDs that may open a break, R6b), status (draft / approved / retired), uploaded_by, uploaded_at |
| `programme` | id, name, weekday, start, end (local times; end may pass midnight, e.g. 25:00 = 1 am next day, section 13), **studio** (A or B, default A), active_from, active_to, sponsorship_allowed, **promo_mode**, promo_mode_set_at, promo_mode_set_by (player id or user) |
| `programme_change` | date, programme_id, kind (cancelled / special_no_sponsorship / time_change), detail |
| `due_rule` | id, item (recording or group, e.g. CNB), programmes (list, or all), hour (1 = the programme's first hour, or any), frequency (once per programme / once per hour / once per day), strength (**show start** / **opener** / **notice**), carry_forward (bool), active |
| `due_miss` | id, date, programme_id, due_rule_id, reason (didn't fit the breaks taken / programme missed / no valid recording / fault / player offline / carried forward to …) |
| `allotment` | id, slot_start (UTC hour start), programme_id, deal_id, waiting_since, origin (planned / recovered), state (open / played / missed / cancelled), play_id? |
| `play` | id, player_id, player_seq, studio, programme_id, slot_start, **allotment_id?** (the planned spot it filled), recording_id, sha256, category_id, deal_id?, counted, **on_air** (false in test mode, 6.4), source (break / button / show_start), break_id?, started_at, ended_at, played_ms, duration_ms, completed, clock_offset_ms, prev_hash, hash |
| `break` | id, player_id, programme_id, requested_ms, mode, built_at, started_at, items (JSON) |
| `log_note` | play_id, note, by, at. The only way to correct the log (R51). |
| `fault` | id, player_id, reported_at, collected_at, note, resolved_at, resolution |
| `player` | id, name, studio, address, key_hash, last_seen, version, clock_offset_ms, disk_free, audio_device, **mode** (on air / test), **expected_online** (when a programme is scheduled in its studio / always / never), status |
| `setting` / `setting_history` | key, value / key, old, new, by, at (R28) |
| `user` | id, name, password_hash (PBKDF2), role (admin / manager) |
| `notification` | id, kind, subject, body, created_at, sent_at, error |

The player has its own small database. It holds the current plan bundle, its own `play` and `event` rows (with a local sequence number), the allotments its own plays have filled, and the list of audio hashes it has stored. Events include promo-mode changes, start-of-show acknowledgements (5.1a) and faults.

---

## 4. Planning (server)

### 4.1 Building slots
For each date in the **planning horizon** (today plus the next 13 days), the planner:
- takes the programme grid, applies any programme changes, and drops cancelled programmes;
- marks programmes flagged as special or no-sponsorship as zero-capacity;
- turns each remaining programme into clock-hour slots. Each clock hour gets one **capacity bucket**, shared by every programme in that hour.

Bucket capacity is the working target (default 270 s, R11), minus any counted items that due rules will place there. With today's rules there are none.

### 4.2 Weekly quota per deal
A deal's weekly need depends on its type:
- **Per-week deals:** the quota, pro-rated for the days the deal is active that week (start or end mid-week, suspensions).
- **Total-over-period deals:** the remaining total, spread evenly over the remaining weeks.
- **Event deals:** the quota spread over each event's lead window (for example the 6 days before a market).

### 4.3 Allocation
This is the same greedy method the analysis tested. On the real 2026 grid it placed 100% of the observed volume with no hour over 270 s.

1. Order deals by obligation (Contracted, then Target, then Filler), then by priority, then by **scarcity**: how few eligible slots they have compared with how many plays they need.
2. Go round-robin through the deals. Each round places **one** allotment per deal into the best eligible slot. A slot is eligible when:
   - the deal is active on that date, and the slot is inside its event window;
   - the programme and hour restrictions allow it;
   - it is under the deal's maximum per hour and per programme;
   - there is an approved recording valid on that date;
   - the bucket has room for the deal's longest current recording.

   "Best" means, in order: the programme doesn't already carry the deal that day, then the day carries the fewest plays of this deal, then the bucket is the least loaded. Remaining ties are broken deterministically by a hash of (week, deal, slot), so the same inputs always give the same plan.
3. **Required programmes** (e.g. a sponsor on the show named after it) are placed first.
4. A play that can't be placed becomes a **shortfall record**, with one of these reasons:
   - no eligible slots;
   - no valid recording;
   - every eligible hour is full at the target;
   - restrictions too narrow.

   Shortfalls go into the weekly report and never vanish (R25).

### 4.4 Re-planning and recovery (R24)
The planner runs **after every sync cycle that brings new plays**, after any change to deals, recordings, programmes or settings, and at the top of every hour.

- **The past is fixed.** Allotments in finished slots become *played* or *missed*. A missed allotment gets a reason (section 4.5).
- **The current hour is left alone,** apart from new recovered allotments added to it, so the studio screen doesn't change under the presenter. **Except an hour never planned at all** (decided 1 Dec 2026): when deals or recordings are confirmed mid-hour, or on the very first run, the current hour is planned for the time it has left, if at least 15 minutes remain, with the working target cut in proportion (40 minutes left: two thirds of it).
- **The future is topped up, not rebuilt.** For each deal, the remaining need for the period is the quota, minus complete counted plays, minus open allotments in the **current and future** slots. Counting the current hour's open allotments stops each re-plan adding duplicate make-up spots.
  - If the need is above zero, new **recovered** allotments are added. Their *waiting-since* time is that of the missed spot they replace, so they play before ordinary allotments. They are placed using 4.3 within the **recovery period**. This is a setting, default **at least 48 hours, rolling into the next week if needed**, so a spot missed late on Sunday can still be made up on Monday or Tuesday. Recovered plays count toward the week the spot was missed in. A **week runs Monday 05:00 to Monday 05:00** (broadcast days, section 13).
  - If the need is below zero (a deal got extra plays), its latest future allotments are removed.
- Topping up rather than rebuilding keeps the plan stable, and keeps the players' local copies valid.
- **As built (stage 1):**
  - Each missed allotment gets exactly one make-up allotment, placed in the earliest hour with room before its deadline. A make-up that is itself missed gets another, with the same deadline.
  - A deal planned for the first time in a week that has already started gets only the share for the days still ahead.
  - Recovered allotments have priority over the week's remaining planned ones. Planned spots that no longer fit are reported as shortfalls, never dropped silently.

### 4.5 Why a spot was missed (R46, R60)
When a slot ends with allotments still open, the server tags each one with the first reason that fits:

| Condition | Reason |
|---|---|
| A fault was reported on that studio's player within the slot (±10 min) | **Fault** (not the programme's fault) |
| No player was reachable, and no plays from either studio came in for the slot | **Player offline** |
| A programme change cancelled it after planning | **Cancelled** |
| No break was taken at all during the programme | **Programme missed** (R26) |
| Breaks were taken, but these spots weren't in them, or were stopped | **Not played in breaks** |

The management report shows the programme and time, never a presenter name (R54).

### 4.5a Notices and openers that didn't play
When a programme ends, the server also checks its due items.
- **Not played and not carried forward:** a `due_miss` is recorded, with the same kinds of reason as in 4.5. Most often it is "didn't fit the breaks taken" (every break was too short for a 2-minute CNB) or "no valid recording" (that week's CNB wasn't uploaded).
- **Carried forward:** the rule moves to the next programme that airs instead (5.1a), and the miss records where it went.

The weekly report has a **Notices not played** section listing programme, time, item and reason. It is a report entry, not an alert.

### 4.6 Capacity warning (R61)
Each night the planner compares the committed counted seconds for the next two weeks with the total target capacity. Above the warning level (default 90%) it raises a notice on the dashboard.

---

### 4.7 Programme grid from the website (decided 28 Nov 2026)
The station website's program guide (the MetaRadio WordPress plugin) is the one place the programme grid is kept. The website, the logger and this system all read it, which also gives management a reason to keep the public guide current. The studio whiteboard is the station's real source of truth, so management keeps the website matching the whiteboard.

- **Feed:** `https://www.rbm.org.au/wp-json/metaradio/v1/stationguide/?station=1` (`guideUrl` in the server's `rbm.json`; empty turns the sync off and the Programmes page is edited by hand). It lists the next seven days, dated: programme ID, name, start and end. MetaRadio dates a show ending at midnight with its start date; the sync reads that as midnight that night.
- **Hourly sync** (`guideEveryMin`, default 60), and a "Check the website now" button on the Programmes page.
- **What the website decides:** each programme's name, day and times. On the Programmes page these are read-only for website programmes, marked "website".
- **What stays here:** studio, sponsorship, promo mode, due rules and the programme's own recordings, all keyed by our programme ID, which never changes.
- **Matching:** by the website's programme ID and the day, because one website programme can fill several days (The Breakfast Show is Monday and Wednesday; Good Morning Country is all five weekdays) while here each weekly slot is its own programme. The first sync links existing programmes by day and start time, or by day and name.
- **New on the website:** a new programme with Studio A, Automatic, and **no sponsorship** until management sets it up, so a network show or one-off special is never given spots. Management is told.
- **Moved or renamed:** applied; the planner re-plans. Management is told.
- **Missing from the website:** the feed is a dated week, so a missing show may only be off for one week. It is **cancelled for that date only** (a one-off change marked "website", undone if it comes back). After 14 days missing it is **ended**. Management can also end a show straight away: **End this programme** on its page (or **End it** next to "not on website" on the Programmes page). Ending sets its last day to yesterday; nothing is deleted, because its plays, reports and due rules refer to it. Ended programmes are folded away under "Ended programmes", where **Bring back** undoes it. An ended programme stays ended even while the website still lists it (added 5 Dec 2026).
- **Held for a person** (Apply / Not now on the Programmes page, with an alert): the first sync; any sync changing more than a quarter of the grid; and any feed where more than half the grid vanishes at once, which is much likelier a website fault.
- **Never trusted when broken:** if the website can't be read, answers with something that isn't the guide (for example a hosting "Account Suspended" page), or is empty, the grid stays as it was, the page shows the problem, and you get an alert if it has been failing for six hours.

## 5. Building a break (player)

The break builder is a **pure function**: no clock, file or network access inside it. It is shared by the player, the simulator and the tests.

**Inputs.**
- The time now, corrected by the measured clock offset (section 13).
- The slider length L.
- The promo mode.
- The current slot's open allotments, **minus any already filled** by this player's own log or by the other studio's plays (7.4). The player crosses an allotment off the moment it is played, whatever the plan bundle says, so a spot can't play twice while the bundle catches up.
- Seconds counted so far this clock hour: this studio's own log plus the other studio's totals (7.4).
- The due rules and recent plays, for repeat gaps and due status.
- Recording metadata and settings.

### 5.1 Steps
1. **Sponsorship.** Take the open allotments **by obligation first** (Contracted, Target, Filler), **then longest waiting**. A recovered Filler spot can never push out this hour's Contracted spot. For each one:
   - **Choose the recording:** the deal's approved recordings valid today, in the right date variant (R23). Rotate them by `weight` and by how often each has played.
   - **Add it** if the hour's counted total plus this item stays within the **working target**, and the break so far plus this item stays within L.
   - **Spot crossing the hour:** if the item would cross the top of the hour (the builder knows each item's expected start), its seconds are split between the two hours, and both hours must have room.
   - **Safeguard:** the **300 s hard limit** is checked again as a separate guard that can't be turned off (R29). If something upstream is wrong, a counted item is dropped rather than broadcast over the limit.
   - **Partly played spots:** a counted spot that is stopped part-way has still put seconds on air. Those **played seconds count toward the hour's limit**, but the spot doesn't count toward the sponsor's quota and stays on the list to play.
2. **Due items.** Evaluate the due rules (5.1a).
   - **Show-start items** (content warning, Codes of Practice) are meant to play at the start of the show from the start-of-show card (6.2). Any that haven't played by the first break go first in it.
   - **Openers** are always added to the programme's first break, whatever L is: the slider's minimum rises to include them.
   - Anything already played (from the card, a button or an earlier break) is never added again.
   - **Notices never go in an ordinary break (decided 19 Dec 2026, at management's request).** Once anything that must open the show has played, the next break is the first due notice **alone**, at its own length: the slider is replaced by "Next break: CNB on its own (2:06). Your sponsors play in the break after." Sponsors wait for the following break. A notice that would push counted sponsorship over the hour's target (a BMCC notice while undecided) waits instead. With CNB and BMCC both due, each gets its own break.
3. **The hour's required promos (both modes, decided 1 Dec 2026).** Until `promoMinPerHour` promos for other programmes (default 1) have aired this clock hour in either studio, from breaks or buttons, the break includes promos to make up the difference, chosen as for filler below. They come after sponsorship and notices and before IDs when L is short; one that doesn't fit is shown as not in this break. In a short break the last promo may be swapped for one that better fits L.
4. **IDs and more promos (Automatic mode only, R4a).**
   - **The show's own ID:** one of the programme's own IDs, rotating, in **every** break. It goes last, leading back into the show. IDs played from the buttons don't suppress this (R4b).
   - **A station ID:** one from the pool management has ticked (R6b), least played first, at most 20 s, in every break.
   - Both are in the default length and get in before promos when L is short.
   - **Filler:** fill up to L with **promos for other programmes**, chosen by R4f:
     - leave out the programme on air, and any promo played (by either studio) within the repeat gap;
     - score the rest by fewest plays this week, then featured weight, then how soon the promoted show airs (within the look-ahead window).

     The builder picks greedily, then swaps the last item for a shorter one if that brings the total closer to L. This is the "snap to whole items" in R2.
5. **On-air order.** This follows the order of today's run sheets (5.1b):
   1. show-start items not yet played, then openers (Acknowledgement or Welcome to Country);
   2. a station ID;
   3. notices (CNB, BMCC);
   4. sponsorship, as one unbroken run;
   5. promos for other programmes;
   6. the show's own ID, last, so the break leads straight back into the show.

   **Changed 28 Nov 2026.** The run sheets put the own ID near the top of the hour, and this list first put it first in the break. But sheets list items per hour, not per break, so they can't show whether an ID opened or closed a break. The station chose own ID last, leading back into the show, and a station ID to open every break.

   Two sponsors from the same competitor group (`sponsor.competitor_group`) are never placed next to each other.

   **Choosing what fits is separate from the order it airs in.** When L is short, show-start items, openers and sponsorship left to play get in first (steps 1–2), and promos last. A presenter who stops a break before its sponsors play leaves them still to play, and they are recovered (R5, R24).

### 5.1a Due rules in practice
- **Starting rules (from today's sheets, July–November 2026):**

  | Item | Programmes | Rule |
  |---|---|---|
  | Content warning | Biig BoyZ, Strangers In The Night, The Annex, Drum N Bass | Show start |
  | CBAA Codes of Practice | Monday Breakfast, Friday Breakfast, Beatles Hour, The Sunday View | Show start |
  | Acknowledgement or Welcome to Country | 17 programmes, including every weekday breakfast, Beatles Hour, The Sunday View, Blackheath Show, Biig BoyZ and MYST | Opener, hour 1. Carries forward if it is the first programme of the day. |
  | Community Noticeboard | 51 of 61 programmes | Notice, hour 1 |
  | BMCC notices | Weekday breakfasts and Blackheath Show | Notice, hour 1 |

- **Show-start reminder.** If a show-start item hasn't played 5 minutes after the programme starts, an amber line appears with a one-click button: "Content warning not played yet – [Play it now]". Colour is never the only signal.
- **Carrying forward** (fixes the case where the first programme of the day doesn't go ahead). For a rule marked *carry forward*, the item becomes an opener in the **next programme that airs that broadcast day** (05:00–05:00, section 13) only if its programme was:
  - **cancelled** (a programme change), or
  - **detected as missed:** no plays from either studio **and** no start-of-show acknowledgement. Tapping OK on the start-of-show card counts as "this programme is on air", so a show that aired without using the system isn't mistaken for a missed one.

  It never duplicates: at most one Acknowledgement or Welcome to Country per programme. If the next programme already carries one, the carried item merges with it.
  - The player decides this from its own log plus the other studio's plays (7.4), so it works offline.
  - The server applies cancellations ahead of time through the plan.
- Management can add, edit or switch off rules on the Programmes page (R28).

### 5.1b How the order was checked
The order comes from 1,596 hour blocks on 849 run sheets (July–November 2026):

| Item | Average position in the hour (0 = top, 1 = bottom) | Evidence |
|---|---|---|
| Content warning | 0.00 | Always first |
| Codes of Practice | 0.05 | Before every sponsor |
| Own show ID | 0.10 | First item in 49% of hours; before sponsors 99% of the time |
| Acknowledgement / Welcome | 0.11 | Before sponsors 100%; before the own ID 87% |
| Station ID | 0.20 | Before sponsors 83% |
| CNB / BMCC | 0.28 | Before sponsors 95%; 93% in the programme's first hour |
| Sponsors | 0.59 | One unbroken run in 88% of hours |
| Promos for other programmes | 0.79 | After sponsors 76%; last item in a third of hours |

Sheets list items per hour, not per break, so the top of the sheet corresponds to the first break of the hour. That is where the design puts openers and notices. The most common hour patterns are "own ID > sponsors > promos" (233 hours), "own ID > sponsors" (163) and "own ID > CNB > sponsors" (145).

**Output.** The item list, the total length, the counted seconds this break adds, the hour's counted total afterwards, and anything left to play that didn't fit, along with the reason ("over the hour's limit" or "beyond the length you chose").

### 5.2 Slider behaviour (R2)
- **Starting position (changed 6 Dec 2026):** this break's share of what's left this hour. Sponsorship, notices and required promos left to play are divided between the breaks still to come this clock hour, one every `breakEveryMin` minutes (default 15), rounded up to whole items. Items that must go in now (show-start items, openers) and, in Automatic, a station ID and the show's own ID are added on top. In the last `breakEveryMin` minutes of the hour it is everything left. Several short breaks keep listeners better than one long one, which sends them to another station.
- **Minimum:** in a programme's first break, the slider can't go below the length of its openers and any show-start items still unplayed.
- **Dragging:** each drag recalculates the break. The builder runs in microseconds, so the preview updates live.
- **Range:** from the minimum to the maximum length setting (default 30 s to 10 min).

### 5.3 Instant buttons (R6, R6a)
- **What they play:** the button plays that one item straight away and logs it with `source = button`. Instant items never count toward the limit.
- **Effect on the rules:**
  - an instant promo for another programme starts that promo's repeat gap;
  - instant IDs don't stop a break from adding an ID.
- **While a break is playing:**
  - **Safety buttons stay visible and active** (R29). Pressing one, for example Total Fire Ban, plays it **straight after the current item**. The countdown grows to include it.
  - ID and promo buttons are disabled until the break ends.
  - Only one audio item plays at a time, so nothing ever overlaps on air.

### 5.4 What the player does when information is missing
| Situation | Behaviour |
|---|---|
| The server hasn't visited for more than 3 minutes | Works from its local plan. A small "Not synced since 10:42" note appears at the bottom of the screen (meant for you, not presenters). The other studio's totals still arrive directly every 5 seconds (7.4). |
| Neither the server nor the other studio has been heard from for more than 3 minutes | If the other studio played sponsorship earlier this hour, the player assumes it may have played more since. It keeps the hour's remaining capacity at what was left when it last heard, minus what it has played itself. |
| No programme is scheduled in this hour | The screen says "No programme scheduled – breaks play no sponsorship". Breaks can still play IDs and promos, and all instant buttons work. |
| The plan runs out (7 days with no sync) | Breaks still play due items and promos. Sponsorship can't be scheduled, and a red banner says so. |
| A recording file is missing or corrupt (checksum fails) | The item is left out, a fault is raised automatically, and the next valid version is used if one exists. |
| The sound output is lost | The engine tries to reopen the default output at once, then every 2 seconds, and always before a break starts. Only if that fails does a full-width red notice appear ("No sound output – tell the station"). The break button is then disabled, and a fault is raised automatically. |

---

## 6. Studio player

### 6.1 Process
- **One program, self-supervising.** `rbm player` is started at logon (Task Scheduler on Windows, in the signed-in session; a systemd user service on the future Linux kiosk). It starts as a small **supervisor** that runs the actual player as a child process:
  - **Player exits or crashes:** the supervisor restarts it within 2 seconds.
  - **Browser:** the supervisor also opens the studio screen in the first Chromium browser it finds (Brave, Chrome, then Edge; the studio PCs have Brave only), and reopens it if it is closed (for example by Alt+F4). It uses its own browser profile (`C:\RBM\data\browser`), apart from presenters' everyday browsing; sharing a profile would hand the page to an already-open browser as a new tab. **On Windows the screen is kept by its window, not by the browser process** (found 1 Dec 2026): a browser started on a profile that's already open hands over and exits at once, so watching the process opened a new window every few seconds. The supervisor opens the browser only when no window titled "RBM studio" (or its error page) exists, and only once the screen answers. `screen` in `rbm.json` chooses **kiosk** (full screen, the default) or **window** (a normal window that can be moved and minimised, for a PC presenters also use for other things).
  - **Restart logging:** each restart is logged and reported to the server as an event.

  The server role uses the same supervisor.
- **Inside it:**
  - the **audio engine**, which decodes MP3 or WAV, applies the recording's gain, plays to the PC's default output (the desk channel), and is gapless between items;
  - the **builder**;
  - the **local store**;
  - the **sync endpoint** (`:8710`, on the presenter VLAN interface);
  - the **studio screen** (`127.0.0.1:8711`).
- **The browser only displays.** It shows the screen full screen or in a window (a Chromium browser with its own profile, `--no-first-run`, no "restore pages" prompt; Chromium or Firefox kiosk on Linux) and holds no state. Reloading or crashing the browser doesn't stop audio, and the screen reconnects and catches up (live state via Server-Sent Events).
- **Logging is written before sound starts.** A *start* record is written and flushed before each item plays, and an *end* record after it finishes or is stopped. If the player crashes mid-item, the next start logs that item as **not completed**. Only a completed play counts toward the quota (R5).
- **Audio clock.** The audio engine's own sample counter drives the countdown, so the countdown matches what is actually on air.

**As built (stage 3):**
- **Screen updates:** the screen asks the player for its state four times a second, instead of the player pushing updates (Server-Sent Events). On the same PC the cost is negligible, and it's simpler to keep working.
- **Sound device name and Windows volume:** the pure-Go audio library can't read either, so a small Windows-only package (`internal/winaudio`) reads them through Windows Core Audio. The player reports the default output's name and checks the volume and mute every 30 seconds (15.2a). This compiles for Windows but **hasn't been run on Windows yet**; stage 3 is its first real test. A missing or failed output is caught and shown as "No sound output" either way.

### 6.2 Screens (R1–R9, R4d–R4e, R5a)

**Main screen (Automatic mode, mouse-driven)**
```
┌─ green band down both edges ─────────────────────────────────────────────────────┐
│ AUTOMATIC – breaks include station and show IDs, and promos [Auto|Manual]      │
│                                                                                  │
│  THE SUNDAY VIEW · 9am hour                     Sponsorship this hour  2:41 / 4:30│
│  3 sponsors left this hour (1:52)                ███████████████░░░░░             │
│                                                                                  │
│  Break length  [==========●-------------]  3:10                                   │
│  Will play:  Spurs Fan ID · Sponsor C02 · Sponsor C08 · CNB · Promo: Scattered…   │
│                                                                                  │
│            ┌──────────────────────────────────────────────┐                      │
│            │      START BREAK  (3:10, automatic)          │  ← green, words      │
│            └──────────────────────────────────────────────┘                      │
│  Your show IDs:  [Spurs Fan]  [ChasNDave]      Station IDs: [RBM 1] [RBM 2]       │
│  Promos: [Scattered Sounds] [The Annex] [Stranger Than Fiction] …                 │
│  PLAY NOW: [Content warning]  [Language warning]  [Fire ban F]  [Fire ban M]      │
│                                                              [Report a problem]   │
└──────────────────────────────────────────────────────────────────────────────────┘
```
Manual mode works the same way, with these differences:
- the edge band and the button are blue;
- the mode sentence reads "MANUAL – breaks are sponsors and the hour's promo; play your IDs yourself";
- the preview lists no IDs, and promos only up to the hour's minimum.

The "left this hour" line turns amber in the last 15 minutes of the hour (setting), with the words **"– take a break soon"**. Colour is never the only signal (R4e).

**During a break (R5a)**
```
┌──────────────────────────────────────────────────────────────────────────────────┐
│                                   2:14                                           │
│                        (huge, about half the screen height)                      │
│  Now: Sponsor C02                0:31 left          Next: Sponsor C08            │
│                               [EMERGENCY STOP]                                   │
└──────────────────────────────────────────────────────────────────────────────────┘
```
- **Last 10 seconds:** the countdown changes colour and shows "STAND BY – BACK TO YOU". It doesn't say "mic", because the presenter may go to music or another source.
- **No skip button** (R5): skipping a sponsor would use up limit seconds without delivering the play.
- **Stopping:** fades out over 50 ms to avoid a click. Everything unplayed stays on the list to play.

**Other screens**
- **Start-of-show card** (R4e): when the programme changes, a large card appears: "THE SUNDAY VIEW is in AUTOMATIC mode – breaks include station and show IDs, and promos."
  - **Show-start items:** if the programme has any, the card lists them, and the **main button is [Play now (0:36)]**. The alternative is a smaller [Later].
  - **Openers:** the card says they will play in the first break, and offers [Play openers now] for presenters who prefer to open with them.
  - **Never during a break:** the card waits until the break ends, and it never covers the safety buttons.
  - **Tapping OK or Play** records that the programme is on air (5.1a).
- **Notice still to play:** if a notice was left out of a break, the main screen shows "Still to play this show: Community Noticeboard (2:05)". In the last 20 minutes of the programme it turns amber with "– play it in your next break".
- **No modal ever covers the safety buttons.** Cards and confirmations use the area above them.
- **Mode switch confirmation** (R4e): "Switch to MANUAL? Breaks will play sponsors and the hour's promo for another show, but no IDs. You'll play your show and station IDs. [Switch] [Cancel]". The change applies from the next break and is saved for the programme (R4a).
- **Report a problem** (R46): one tap opens an optional short list (no sound / wrong item / screen frozen / other) and a **Send** button. The report is logged at once, and the server collects it on its next visit.

**Look (decided): a vintage valve radio.** Chosen from two clickable previews (valve radio and cassette deck, kept in `design-previews/`).
- **Base:** a walnut cabinet. The screen is made for the studios' 1080p monitors and follows the window's shape (changed 1 Dec 2026): it's 1080 units high and as wide as the window's proportions, from 4:3 to ultra-wide 21:9, then scaled to fit, so any screen or window is filled. Only a window narrower than 4:3 gets bars, above and below. The two columns share the width, and the Will play list gains columns when there's room. so nothing scrolls except a button panel with more buttons than fit. **It can't be left minimised:** on Windows the player checks every 2 seconds and restores the screen's window if it has been minimised, without bringing it in front of other programs.
- **Top:** a glowing amber tuning dial with the needle on 89.1, carrying the programme name and hour and the mode sentence beside a lit "magic eye" lamp. **In Manual the whole dial glows cool blue** and the lamp turns blue, so the mode shows from across the room; the word AUTOMATIC or MANUAL is always printed too. A brass plate holds the station badge, the Automatic/Manual switch (the current mode is the key pressed in and lit, green or blue; the other is a raised ivory key to press), Report a problem and the studio/sync line.
- **Left column:** a needle meter of **sponsorship still to play this hour** (changed 19 Dec 2026: full scale is the working target, so it sits high and in the red while there's plenty left and falls to zero as the hour is done; showing what had played made an untouched hour look calm and easy to ignore), "This hour: 4:08 played of 4:30", and the "left this hour" line; the show-start and notice lines; then the break panel: the length and a brass fader with an ivory knob on one row, the "Will play" list, and START BREAK as a cream Bakelite key with a warm valve glowing on it.
- **"Will play" list:** a two-column numbered list in on-air order, each item with its kind in words (sponsor, notice, promo…) as well as a coloured edge, then anything not in this break and why. It has most of the column's height, and fits a typical break of a dozen items. A longer list scrolls and shows "▼ more – scroll the list", so an item is never silently hidden.
- **Right column:** cream Bakelite buttons in three brass-edged panels: your show IDs, station IDs, promos.
- **Bottom:** the Play now / Play next row, amber buttons with fire bans in red.
- **During a break:** covers both columns but not the top bar or the Play next row. An "ON THE AIR" sign over a large lit dial with the countdown and a draining ring, now playing on the left, next and a small EMERGENCY STOP (hold 2 s; a tap explains it is for emergencies and the break ends by itself; the first hold finishes the item on air, a second cuts at once) on the right, the countdown labelled "ends by itself", and "… then it's back to you" underneath. In the last 10 seconds the dial turns red-hot and "STAND BY – BACK TO YOU" blinks once a second.
- **Other states:** a shower of warm sparks when a break ends; hazard tape for test mode; a bulb-lit card ("Lights up on …!") at the start of a show. Playful touches stay out of warnings, the mode sentence, errors and limits, which stay plain.
- **Guardrails, kept throughout:**
  - colour is never the only signal;
  - nothing flashes faster than once a second;
  - no animation runs under the countdown;
  - every animation stops if Windows asks for reduced motion;
  - no web fonts or downloads (Georgia and Bahnschrift ship with Windows).
- **Report a problem** sits on the brass plate in the top bar, away from the Play now row.
- **Accepted exception to the visual rules below (decided):** at 1920×1080 most text is 19–26 px (headings and key controls larger), not 28 px, and the countdown digits are 160 px inside a dial 46% of the screen height. Instant buttons are 64 px tall; the mode lever 56 px and Report a problem 46 px. On larger screens everything scales up. Kept deliberately so the button panels fit without scrolling.

**Visual rules (mouse-driven screens, decided).**
- **Text size:** body text at least 28 px, the countdown at least 30% of screen height.
- **Contrast:** WCAG AAA contrast for all text.
- **Click targets:** large buttons, at least 64 px tall, with generous spacing so a hurried click can't hit the wrong one. Buttons change clearly on hover.
- **Slider:** a wide bar with a big handle. Clicking anywhere on the bar jumps to that length, and the mouse wheel over it steps one item at a time. Small mouse drags are easier than precise ones.
- **Risky actions are well apart:** EMERGENCY STOP is never next to Start, and must be held.
- **No double actions:** a double-click on START BREAK starts one break only.
- **No icon-only buttons**, and no right-click or keyboard shortcuts that presenters would need to know.

The layout is made for 1920×1080 and scales to other sizes. It also works by touch, in case a kiosk screen later supports it.

### 6.4 Test mode (off air)
Each player has a **mode**, *On air* or *Test*. You set it on the Players page (admin only), and it reaches the player on the next sync.
- **On screen:** test mode shows a wide striped band and the words "TEST MODE – nothing played here counts or goes in reports", so it can't be mistaken for a live studio. The numbers say it too, because the same sponsors are offered again and again: the meter reads "· on-air plays only" and the "left this hour" line ends "– test plays don't reduce this".
- **In the log:** plays are recorded with `on_air = false`. They fill no allotments, use no hour capacity, and are left out of sponsor reports, the compliance view and the weekly report. They are still kept, so tests can be checked.
- **Uses:**
  - stage 3 off-air testing and the soak test (section 20);
  - presenter training;
  - pre-recording in Studio B.

### 6.3 Audio engine
| Concern | Design |
|---|---|
| Decoding | MP3 via `hajimehoshi/go-mp3` (pure Go); WAV via a small built-in reader. Each upcoming item is decoded into memory before it is needed: 60 s of stereo audio is about 10 MB. |
| Output (R41a) | The PC's **default sound output**, which on both studio PCs is the desk channel. Any other output (such as monitor HDMI audio) is disabled during set-up (15.2a). Played through `ebitengine/oto` v3: pure Go on Windows (WASAPI), no C compiler needed. If the output can't be opened or stops accepting audio, the "No sound output" state applies (section 5.4). The player logs the output device's name at start-up, so a changed device shows up in the log. |
| Level (R32) | Each recording's `gain_db` (worked out on upload, section 9) is applied as a linear gain during playback. The audio file itself is never changed. |
| Gaps | Gapless between items. |
| Sample rate | The player opens the output at 44.1 kHz stereo, the rate of nearly all the current library. A recording at another rate is resampled in Go when it is decoded. Windows' own audio engine converts to the device's native rate. |

---

## 7. Server ↔ player sync

### 7.1 Authentication (R29, R42a)
- **Pairing.** Each player gets a random 256-bit key: `rbm pair --studio A` on the server prints a key, which you paste into the player's config once.
- **Signed requests.** Every request from the server carries `X-RBM-Counter`, `X-RBM-Time` and `X-RBM-Sig = HMAC-SHA256(key, method ‖ path ‖ counter ‖ time ‖ SHA-256(body))`.
  - **What the player rejects:** a bad signature, or a counter no higher than the last one it accepted. Replays are blocked by the counter, **not by comparing clocks**, so a drifted clock never cuts a player off.
  - **Clock difference:** `X-RBM-Time` is only used to measure it. `GET /v1/status` returns the player's raw clock, and the server alerts "Studio A's clock is 3 min 10 s fast" rather than "player offline" (section 13).
- **No signed responses.** The request signature plus the log's hash chain (section 10) are enough. The server only accepts log records whose chain links to what it already holds.
- **Transport.** Plain HTTP on the presenter VLAN. Nothing in the traffic is secret, and the signatures protect integrity. TLS can be added later without changing the protocol.

### 7.2 One sync cycle (every 60 s per player; settings `SyncInterval`)
1. `GET /v1/status`: player version, clock, plan version held, highest log sequence, disk free, audio output name and state, and whether a break is playing.
2. Server measures the clock offset from round-trip time and stores it (section 13).
3. `GET /v1/log?after=<seq>`: new play, event and fault records. The server stores them **idempotently** (by player and sequence number) and checks the hash chain.
4. `POST /v1/log/ack?upto=<seq>`: the player marks those records as collected. It keeps them locally for 90 days anyway.
   Also sent in this step if changed: the player's **mode** (on air or test, 6.4) and expected-online setting.
5. If anything changed, the planner runs (section 4.4).
6. **Audio:** for each recording hash in the new plan that the player lacks, `PUT /v1/audio/<sha256>`. The player checks the hash before accepting the file.
7. `PUT /v1/plan`: the new **plan bundle** (section 7.3), sent only if its version changed **and every audio upload in step 6 succeeded**.
   - **The player double-checks:** it refuses a bundle unless every audio file the bundle names is already stored and verified, and keeps the bundle it had. A sync that fails part-way can never leave a plan pointing at missing audio.
   - **Timing:** the player swaps to the new bundle **between breaks only**. If a break is playing, it holds the new bundle and applies it when the break ends (R44).
8. `PUT /v1/relay`: the other studio's plays for the current and previous clock hour, plus promos recently played station-wide (for the repeat gap). This is a backup for the direct studio-to-studio exchange (7.4).
9. If the server can't reach a player for 3 cycles in a row, it marks the player offline. It **notifies you only if the player is expected online** (R46):
   - by default, while a programme is scheduled in that player's studio (`programme.studio`);
   - or always, or never, as set on the Players page.

   So a switched-off Studio B doesn't raise alerts every minute. It notifies you again when the player comes back.

A cycle with no changes is two small requests, about 2 KB. N4: nearly no CPU when idle.

### 7.3 Plan bundle
A single JSON document of about 200 KB per week. It contains:
- the bundle version and the time it was made;
- the horizon (7 days);
- the settings players use;
- categories;
- the programme grid for each date (with changes applied) and each programme's promo mode;
- slots with their open allotments;
- each deal's recordings and rotation state;
- recording metadata (hash, duration, gain, category, programme, validity, voice, variant, weight, featured);
- due rules.

**Audio list.** The bundle lists every audio hash it needs, so the player can check it holds them all before accepting it (step 7).

**Promo-mode changes on the player.** A presenter's change is saved locally at once and also logged as an event. The server picks it up in step 3 and stores it. The most recent change wins, whether it came from a presenter or from a management reset, so a reset made in the office reaches the studio on the next cycle.

### 7.4 Studio to studio
Both studio PCs are on the presenter VLAN, so they can talk to each other directly. That keeps the two-studio safeguard working even when the NUC is down.
- **Every 5 seconds**, each player sends the other a small summary signed with a shared studio key:
  - counted seconds this clock hour and last;
  - allotments filled;
  - promos played in the last hour;
  - show-start acknowledgements.
- **Never under-counting:** the receiving player takes the larger of the two counts it holds (this direct one, or the server relay in 7.2 step 8). A forged or stale message can only make it more cautious, never let it go over the limit.
- **The key** is generated by `rbm pair` and written into both players' `rbm.json`, separate from each player's server key.
- **Network:** this needs one more Windows Firewall rule on each studio PC, allowing TCP 8710 from the other studio PC.
- **Studio change mid-hour:** if Studio A plays sponsorship at 10:20 and Studio B takes over at 10:30, Studio B already knows the hour's total within 5 seconds.

### 7.5 Audio storage on players
Audio is stored by content: `audio/ab/abcdef….mp3`. A changed file is a new hash, so a half-copied or edited file can never be confused with the approved one. Players delete audio that is no longer referenced by any plan from the last 14 days.

---

## 8. Management web pages

Pages are built with Go `html/template`, plain CSS and a little JavaScript. There is no front-end build step (N6). The server listens on the management VLAN interface only (R42).

| Page | What it's for |
|---|---|
| **Dashboard** | This week at a glance: delivery against quota per deal, shortfalls, CNB/BMCC upload status, player status (last seen, clock offset, faults), and the capacity warning. |
| **Deals** | List; add or edit a deal (R20–R21) with plain-language restriction fields ("Only on these programmes", "Only between these hours", "Only in the week before these dates"). A preview shows where the deal would place this week and whether it fits. |
| **Recordings** | Upload (R30) by dragging in a file and choosing what it is for. Duration and loudness are measured automatically (section 9). Every recording has a **Listen** button that plays it in the browser at its adjusted level, so management can check it before approving. The list can be filtered by category, programme and expiry. A **This week's CNB / BMCC** box takes the upload with dates already filled in (R33). |
| **Programmes** | Weekly grid editor; one-off changes (R26); promo mode per programme, with who set it and when, and a **Reset** button (R28). |
| **Plan** | Heat map of counted seconds per clock hour for any week (like the summary heat map in the earlier prototype). Click an hour to see its allotments and plays. |
| **Log** | Search plays; add a correction note (R51); the hourly compliance view (R53). |
| **Reports** | Per-sponsor report for any date range, as CSV or as a printable page that the browser saves as PDF (R52); the weekly management report (R60, including **Notices not played**, 4.5a), generated every Monday at 06:00 and kept. |
| **Settings** | Everything in R28, with history. Fixed safeguards are shown read-only, with an explanation (R29). |
| **Players** | Pairing, status, faults and how they were resolved. |
| **Users** | Admin only. |

**Sign-in.** Username and password, hashed with PBKDF2 from Go's standard library. Sessions are HTTP-only cookies. There are two roles:
- **manager:** everything except users, players and the backup location;
- **admin:** you.

---

## 9. Recordings

- **Accepted formats:** MP3 and WAV, both decoded in pure Go. Other formats are rejected with "Please export as MP3 or WAV". The library's one M4A file is a duplicate of an MP3, so nothing is lost.
- **When a file is uploaded:**
  1. Its SHA-256 is calculated and it is stored as `data/audio/<hash>`. Uploading the same audio twice is detected.
  2. It is fully decoded. Duration comes from the decoded samples, not from tags.
  3. **Integrated loudness** is measured to ITU-R BS.1770-4 / EBU R128: K-weighting, 400 ms blocks, absolute and relative gating. This is about 150 lines of Go, checked against `ffmpeg ebur128` on the current library.
  4. `gain_db` = target − measured loudness, reduced if needed so the peak stays at or below −1 dBFS. The **target loudness** is a setting. Its starting value is the **median loudness of the imported library**, so overall level on the desk doesn't change on day one.
  5. Status is set to **draft**. Management listens to it, checks the details and approves it. A recording uploaded straight onto a deal's page can be approved in the same step.
- **Weekly recordings (R33):** the CNB and BMCC uploads default their valid dates to the next broadcast week. The newest valid recording automatically replaces the previous one. On the reminder day (default Wednesday), if next week's recording is missing, management gets a dashboard alert and a notification.

---

## 10. Proof of broadcast

- **Append-only log (R50, R51).** `play` rows are never updated or deleted. Corrections are `log_note` rows.
- **Tamper evidence.** Each player's records are hash-chained: `hash = SHA-256(prev_hash ‖ record)`. The server checks the chain on collection and keeps it. A page shows whether the chain is intact.
  - **What this catches:** accidental or casual edits to the log, including edits made directly in the database file.
  - **What it doesn't:** someone with full access to the NUC who rewrites the log and recomputes the chain. The off-machine backups (15.3) make that harder to hide, because older copies would disagree.
- **Sponsor report (R52).** Covers a date range and lists, for each play: date, time, programme, recording title, length and whether it played in full. It includes totals against the deal's quota. It is available as CSV, and as a **printable A4 page** that the browser saves as PDF ("Print → Save as PDF"). No PDF code is needed.
- **Compliance view (R53).** Counted seconds per clock hour, summed across both studios, for any period.
  - **Worked from what actually aired:** each counted play's played seconds, split between clock hours by its actual start and end times. A spot from 9:59:40 to 10:00:25 adds 20 s to 9 am and 25 s to 10 am, and part-played spots count for the seconds they aired.
  - **Test-mode plays are left out.** Any hour over the working target is highlighted; an hour over 300 s should be impossible, and would be shown in red and notified.
- **No presenter names anywhere (R54).**

---

## 11. Notifications

The notifier sends one message for each of these events:
- a fault reported;
- a player unreachable for 3 cycles **while it is expected online** (7.2 step 9), and again when it recovers;
- a player's clock more than 5 s out, giving the actual difference;
- a player's sound output changing name, or its supervisor restarting it more than 3 times in an hour;
- a player left in **test mode** during a programme scheduled in its studio;
- a hash chain broken;
- an audio file missing on a player;
- a CNB or BMCC recording missing on the reminder day;
- a backup failing;
- disk below 10%.

Delivery (decided):
- **ntfy**, always. Each alert is an HTTPS POST to the ntfy topic set in Settings, using the public ntfy.sh service or a self-hosted ntfy server URL. Because ntfy.sh topics are public to anyone who knows the name, the topic name is generated as a long random string, and an access token is used if one is configured. Priority is set by alert type: faults and an over-limit hour are urgent; reminders are normal.
- **Email** as well, **if an SMTP relay is configured** in Settings (Go standard library).

Both use only the Go standard library. Messages that can't be sent are queued and retried. Settings has a **Send test alert** button. This requires the NUC to reach ntfy over HTTPS (outbound port 443).

**If the NUC itself dies, nothing above can fire.** So the server also sends a **heartbeat** every 5 minutes to an external check service: healthchecks.io, its free tier, or any URL set in Settings. The heartbeat contains no station data. If the pings stop for 15 minutes, that service alerts you by its own ntfy or email integration. The heartbeat is only sent while the planner, sync and backups are healthy, so a hung server also stops pinging.

---

## 12. Where the rules are enforced

| Rule | Enforced in |
|---|---|
| 300 s hard limit (R29) | **Player builder** (an independent guard, not a setting); **server planner** (never plans above the target, which is itself capped at 300); **compliance check** after collection (alerts if ever breached) |
| Working target (R11, R28) | Planner and builder |
| Partly played spots (R10) | Their played seconds count toward the hour's limit in the builder and the compliance view; they never count toward quota |
| Test mode (6.4) | Test plays never fill allotments, use capacity or appear in reports |
| Counting by category only (R13, R29) | Data model: plays copy `counted` from the category when they are logged. There is no counting field the presenter can touch. |
| Safety buttons always visible (R29) | Built into the studio screen layout, not configurable; active during breaks; never covered by a card |
| Nothing plays on its own (R3, R29) | The audio engine only starts on a button press, and the break queue ends after its last item |
| Only the station's server (R29) | HMAC check on every sync request |
| Log can't be edited (R51) | No update or delete paths in the code; hash chain |

---

## 13. Time

- **Time zone.** Clock hours follow `Australia/Sydney`, with the time-zone data embedded in the program (`time/tzdata`). Windows doesn't ship the IANA time-zone database, so embedding it is required, and it makes Windows and Linux behave identically, including daylight-saving changes. Slots are keyed by the UTC instant at which the local hour starts, so the repeated or missing hour at a DST change is handled without special cases. No programmes air at 2–3 am anyway.
- **Broadcast day.** A broadcast day runs from 05:00 to 05:00 local time. A programme starting at 23:00 and ending at 01:00 is stored with `end = 25:00` and belongs to the day it started on, for due rules, carry-forward and the weekly report. Its clock-hour slots still fall on the real dates and hours.
- **Clock drift.** Each sync cycle measures the player's clock offset against the server (round trip ÷ 2). The NUC keeps time with Windows Time (NTP); the server checks its own sync status daily and alerts if it has drifted.
  - The player **uses the corrected time** for clock hours and log times, and logs the offset used.
  - Over 5 s, you are notified with the actual difference ("Studio A is 3 min 10 s fast") so you can fix the PC's time setting. Sync keeps working however far out the clock is (7.1).

---

## 14. Security summary
- **Management pages:** reachable on the management VLAN only, behind sign-in (R42).
- **Studio screen:** localhost only, with no sign-in, because presenters must never need one (R54).
- **Player configuration** (pairing key, studio name): kept in `rbm.json` on the PC, not on any screen.
- **Sync:** every request from the server is HMAC-signed, with a counter to stop replays (7.1). Studio-to-studio messages are signed with a separate studio key (7.4).
- **Host firewall:** the player's sync port is also limited by the PC's own firewall to the NUC's address. This is a rule on the studio PC, not on the network.
- **Uploads:** checked for size, format and decodability before they are stored. Nothing uploaded is ever run as code.

---

## 15. Packaging, deployment and upkeep

### 15.1 Folder (N3)
```
C:\RBM\                    (anywhere; copy the whole folder to move or back up)
├ rbm.exe                  the program (both roles; Linux copy is `rbm`)
├ rbm.json                 role, ports, data folder, (player) studio name, pairing key, device
├ data/
│  ├ rbm.db                SQLite database (server or player)
│  ├ audio/ab/…            audio by hash
│  └ backups/              (server) nightly database copies
└ logs/                    rotating text logs, kept 30 days
```

### 15.2 Installation
| Machine | How it runs |
|---|---|
| NUC (server, **Windows 11**) | `rbm.exe server`, started by Task Scheduler **at system start-up, whether or not anyone is signed in**, under a dedicated local account. The task is created from an exported XML in the runbook, with every default that could stop it switched off: no 3-day time limit, runs on battery, never stopped when idle. The program supervises itself (6.1). It needs no extra software and no Windows service code. It listens on the management interface, port 8700, with a Windows Firewall rule allowing that port from the management VLAN only. It shares the NUC with its remote-access role (N4): about 50 MB of memory and near-zero idle CPU expected. **As built (first install, 30 Nov 2026):** the account needs the "log on as a batch job" right, which the installer grants (without it Windows refuses silently); the trigger also repeats every minute, so the server is started again whatever stopped it; and the server keeps retrying its address at boot instead of exiting when the network isn't up yet. |
| Studio PCs (Windows) | Player started at logon by Task Scheduler (exported XML, same settings as the NUC), in the signed-in session so it uses that session's default sound output. The supervisor opens the studio screen (Brave, Chrome or Edge, full screen or in a window) at `http://127.0.0.1:8711`. Windows Firewall allows inbound TCP 8710 from the NUC's address and the other studio PC only (7.4), **on all network profiles**. **As built:** the task runs `rbm player --background`, so there is no console window for a presenter to close (closing it used to stop the player), and its trigger repeats every minute, so the player is started again whatever stopped it. |
| Studio PCs (future Linux kiosk) | A systemd user service for the player, and a kiosk session (e.g. `cage` + Chromium). Same folder, Linux copy of the program. |

### 15.2a Studio PC set-up checklist
There is no fallback (R45), so each studio PC is set up so that Windows itself can't interrupt a show. Every item is in the runbook, with a script that applies and checks it:
- **Automatic sign-in**, so the player and the screen come back by themselves after any restart. By default to a dedicated standard "Studio" account; a studio PC that already signs in to its own account (Studio B signs in to "RBM") uses that one instead (`-StudioUser`), so presenters keep everything else on it.
- **Windows Update:** active hours 06:00–02:00, no automatic restart while signed in, and updates installed in a 02:00–05:00 window.
- **Silence:** Windows sound scheme set to *No Sounds*, notifications and Focus prompts off. The desk channel is the default output, so any system sound would go to air.
- **One sound output:** any other playback device, such as the monitor's HDMI or DisplayPort audio, is disabled, so Windows can't switch to it (for example when a monitor is swapped). This is done by hand (Sound settings, or the display audio device in Device Manager) and checked in stage 3. The player's device-name alert still catches a later change.
- **Power:** sleep, screen-off and USB selective suspend all off.
- **Volume:** Windows master volume fixed at 100% and unmuted. The player checks it on every sync, and if someone changes it you get an alert and the screen shows "Windows volume changed".
- **Defender and SmartScreen:** there's no code-signing certificate (checked 28 Nov 2026), so `rbm.exe` gets a Defender exclusion for `C:\RBM\`, with the downloaded-file block removed, so it isn't quarantined or blocked.
- **Browser:** the screen runs in its own browser profile with first-run and "restore pages" prompts off (command-line switches, so it works with Brave, which the studio PCs use).

The NUC gets the same Windows Update, power and Defender settings.

### 15.3 Backups (R47)
- **Database:** every night at 02:00, `VACUUM INTO data\backups\rbm-YYYY-MM-DD.db`. 14 daily and 8 weekly copies are kept.
- **Audio:** files never change once stored, so backing them up is just copying new files.
- **Off-machine copy (required):** a second location in Settings (for example a NAS share, but not the logger, R42) receives both after each nightly run. Until a location is set, the dashboard shows a red "No off-site backup" warning and you get a daily alert. A failed backup triggers a notification.
- **Restore test:** the runbook includes a quarterly restore test: restore last night's copy to a spare folder, start it as a server on a different port, and check this week's plays are there.

### 15.4 Upgrades
- **Process:** replace the program file and restart.
- **Database changes:** the database carries a schema version, and numbered migrations run automatically on start-up after an automatic backup.
- **Version mismatch:** the server shows each player's version and warns about mismatches. The sync protocol is versioned (`/v1/`), so a newer server can still sync older players during an upgrade.
- **Later option:** the server pushes signed player updates. Not in v1.

---

## 16. Dependencies (N6)

| Dependency | Why | Used by |
|---|---|---|
| Go standard library | Web servers, templates, JSON, HMAC, PBKDF2, SMTP, embedded files, time zones | both |
| `modernc.org/sqlite` | Embedded SQLite in pure Go: no C compiler and no database server | both |
| `github.com/hajimehoshi/go-mp3` | Pure-Go MP3 decoding, for loudness measurement and playback | both |
| `github.com/ebitengine/oto/v3` | Audio output to the default device. Pure Go on Windows; on Linux it uses ALSA, which needs a C compiler at build time (only for the future Linux kiosk). | player only |

**Build.**
- **Windows (NUC server and studio players):** `CGO_ENABLED=0`, pure Go. One program file, `rbm.exe`, serves both roles.
- **Future Linux kiosk player:** needs a C compiler for ALSA. It is built on the kiosk itself or cross-compiled with `zig cc`, which only matters when the kiosk arrives.
- **Release command:** one `make release` (or a short PowerShell script) produces the binaries. The Go version is pinned in `go.mod` and builds use `-trimpath`, so they are reproducible.

---

## 17. Code layout

```
cmd/rbm/              main: server | player | pair | import | simulate | version
internal/clock/       Sydney time, clock-hour slots, DST, offset handling
internal/model/       shared types (Category, Deal, Recording, Slot, Allotment, Play …)
internal/plan/        planner (pure): slots, quotas, allocation, re-plan, shortfalls
internal/breaks/      break builder (pure): sponsorship, due rules, promos, ordering
internal/audio/       decode (mp3/wav), loudness (BS.1770), engine (oto, player only)
internal/store/       SQLite access + migrations (server and player schemas)
internal/sync/        protocol, HMAC signing, server client, player endpoint, studio-to-studio exchange
internal/supervise/   supervisor: restarts the worker, opens and reopens the studio screen
internal/web/mgmt/    management pages
internal/web/studio/  studio screen + live state stream
internal/report/      CSV, printable report pages, weekly report
internal/notify/      ntfy + SMTP
internal/importer/    one-off import from today's library, run sheets and register
internal/sim/         simulator (section 19)
```
The planner and the break builder take plain data in and return plain data out. That is where the rules live, so that is where the testing effort goes.

---

## 18. Moving from today's system (`rbm import`)

A one-off import that reads the existing files without changing them, reusing the analysis already done:

| Source | Becomes |
|---|---|
| Promo library (179 real files) | Recordings, with categories inferred from the sheets' colour and column (black/Spons → sponsorship, green/RBM → station or programme ID, blue/CSA → community, red/CSA → safety), programme links from file names ("Sunday View … In Show"), duplicates detected by hash. **All imported as draft**, for management to confirm on one page. |
| Latest run sheet per programme | Programme grid (true clock times; Drum N Bass and Shiny Side Up flagged for confirmation) and each programme's own IDs. Promo mode starts as Automatic (R4c). |
| Run sheets July–November 2026 | The starting **due rules** (5.1a): which programmes carry content warnings, Codes of Practice, Acknowledgement or Welcome to Country, CNB and BMCC, and in which hour. Imported as draft for management to confirm. |
| Provisional register | Sponsors, and deals as **draft**, with recent weekly volumes as starting quotas. Undecided counting categories are marked for management decision. |
| 2026 history | Not imported as plays (the paper sheets aren't proof of broadcast). Kept only to seed the simulator. |

Nothing plans or plays until management has approved the drafts.

**As built (stage 2):** the import runs in two steps.
1. A development tool (`rbm/tools/fixture_from_register.py`) reads the run sheets and the provisional register into one station file. This runs once, on any machine with Python.
2. `rbm import` then measures and stores the real audio from the library and loads everything into the NUC's database as drafts.

Reading the run sheets is a one-off migration, so it wasn't rebuilt in Go.

**Also as built:**
- Management sign-ins are held in memory, so restarting the server signs everyone out.
- Sponsor reports are printable pages, saved as PDF from the browser (design 10).

---

## 19. Testing

1. **Unit and property tests** on the planner and builder, over thousands of random inputs:
   - no clock hour ever goes over 300 s counted, whatever the inputs;
   - a break never goes over L beyond one item's snap;
   - nothing is scheduled outside a deal's dates or restrictions;
   - every unplaced play becomes a shortfall;
   - recovered allotments always go first;
   - openers are always in a programme's first break, and a carried-forward opener appears in the next programme that airs;
   - every due item that doesn't play becomes a `due_miss` with a reason;
   - plays are consistent across the hour boundary;
   - a spot already played (by either studio) is never offered again, even with an out-of-date plan bundle;
   - Contracted spots are never displaced by recovered Filler spots;
   - test-mode plays never affect quotas, capacity or reports;
   - a safety button pressed mid-break plays straight after the current item.
2. **Loudness** checked against `ffmpeg ebur128` on all library files (within ±0.3 LU), and against EBU's reference test signals.
3. **Simulator (`rbm simulate`).** Runs whole weeks on the real 2026 grid and deals with modelled presenters: how often they take breaks, slider lengths, early stops, missed shows (0–20%), player outages and server outages. It reports quota delivery, recovery, hourly load, and shortfalls with reasons. **Pass criteria:**
   - zero hours over 300 s;
   - with up to 10% of programmes missed, at least 98% of Target and Contracted quotas delivered within their recovery period;
   - every undelivered play reported with a reason.
4. **Player soak test** on a Windows PC for 7 days with scripted breaks and button presses. Pass criteria: stable memory, no audio glitches, and a clean log chain. Includes pulling the network, unplugging the audio device, killing the player and the browser, and changing the PC clock by several minutes. Runs in **test mode**.
5. **Studio usability check** with at least four real presenters, including the least confident with computers, using one-line tasks such as "Take a 3-minute break", "Play your show ID", "Switch to manual" and "Stop the break now". The screen ships only when each task succeeds without help.

---

## 20. Rollout

| Stage | What happens | Leaves when |
|---|---|---|
| 1. Build and simulate | Code, tests, simulator on the 2026 data | Simulator passes the criteria in section 19 |
| 2. Server on the NUC | Import; management confirms deals, recordings and grid; plans built. Paper sheets carry on. | Management has approved the register; weekly plan looks right |
| 3. Studio B off air | Studio PC checklist applied (15.2a). Player on the Studio B PC in **test mode** (6.4), playing into the desk with the channel closed. Sync, studio-to-studio exchange, audio device, clock and countdown checked. Presenter training uses test mode too. | Soak test and usability check pass |
| 4. Pilot on air | Studio A player switched to **on air**. 3–4 willing programmes use it; every other programme stays on paper. | Two weeks with no on-air problems and correct logs |
| 5. Everyone | All programmes on the player; paper retired | Two clean weeks; you sign off |

Paper stays only until the end of stage 4. From stage 5 there is no fallback, as decided (R45).

---

## 21. Risks

| Risk | Mitigation |
|---|---|
| Both studios carry sponsorship in the same clock hour (studio swap mid-hour) | Direct studio-to-studio exchange every 5 seconds (7.4), with the server relay as backup. What's left is a gap of under 5 seconds, or both studio PCs unable to see each other. In that case the player stays at what was left when it last heard (5.4). |
| Another sound output appears on a studio PC (e.g. a headset plugged in) and Windows makes it the default | The player logs the device name at start-up and on every sync. The server alerts you if it changes from the paired name. |
| Presenters find the screen confusing | Mode and state always stated in words; usability check before rollout; a one-page "How to take a break" card in each studio (`docs/how-to-take-a-break.html`, printed) |
| Windows interrupts a show (update restart, system sound, sleep) | Studio PC set-up checklist (15.2a), self-supervising player, volume and device checks |
| The NUC dies without warning | External heartbeat (section 11); players keep working for 7 days |
| Single maintainer | Small codebase, pure-function core, this document, a runbook (`docs/runbook.md`) covering install, pairing, restore and common faults |
| Studio PC clock or audio device changes | Clock correction plus alerts; "No sound output" state plus a fault |
| Management falls behind on CNB/BMCC or new deals | Reminders, dashboard alerts; breaks still run without them |

---

## 22. Decisions taken on the design questions

| Question | Decision | Effect |
|---|---|---|
| NUC operating system | **Windows 11** | Server runs as a start-up task (15.2); Windows build only for now |
| Alerts | **ntfy**, plus **SMTP if configured** | Section 11 |
| Studio screens | **Mouse-driven** | Section 6.2 visual rules |
| Studio PC firewall rule | **You'll add it** | Section 15.2 |
| Sound output | The desk channel is each PC's **default output**, so the player uses the default output. Other outputs (e.g. monitor HDMI audio) are disabled during set-up | `oto` gives the default output; the Windows build is pure Go (16); 15.2a |

**Checked before stage 3 (28 Nov 2026):**
1. **Sound output:** the desk channel is the default output on each studio PC. Some may also have the monitor's HDMI audio output, which is disabled during set-up (15.2a) and checked in stage 3.
2. **ntfy:** the NUC has internet access, so it should reach ntfy over HTTPS. Confirmed for real by the test alert in stage 2.
3. **NUC processor:** x86-64, so the existing Windows build (`GOARCH=amd64`) is right.
4. **Code signing:** no certificate, so the Defender exclusion is used (15.2a).
5. **Studio-to-studio network:** **not yet in place.** Studio B is on the management VLAN until a new Ethernet run separates it from the Dante devices. See below.

**Studio B on the management VLAN (temporary).** The management VLAN can reach the presenter VLAN, but not the other way round. So until Studio B moves:
- **Server to Studio B, and Studio B to the NUC:** work as normal.
- **Studio B to Studio A (direct exchange, 7.4):** works, so Studio A always knows what Studio B played within 5 seconds.
- **Studio A to Studio B:** blocked. Studio B only learns what Studio A played through the server relay (7.2 step 8), which takes up to about two sync intervals (around 2 minutes at the default 60 s) instead of 5 seconds, and not at all while the NUC is down. So a handover from Studio A to Studio B mid-hour could briefly under-count Studio A's sponsorship.
- **Effect on rollout:** none for stages 3 and 4. Studio B is off air in test mode, and the pilot is in Studio A. **Move Studio B to the presenter VLAN before stage 5**, when it carries sponsorship. When you do, re-run `Install-RbmStudio.ps1` on both PCs with the new address and re-pair Studio B.
- **Also while it's there:** Studio B signs in automatically and sits on the management VLAN, so anyone at that PC is on the office network. The Studio account is a standard user and the management pages need a sign-in, but keep it in mind.

## 23. Requirements coverage

| Requirements | Design sections |
|---|---|
| R1–R3, R5, R5a, R8–R9 | 5, 6.2, 6.3 |
| R4, R4a–R4h | 5.1–5.3, 6.2, 7.3 |
| R6, R6a | 5.3, 6.2 |
| R7 | 6.2 |
| R10–R13 | 4.1, 5.1, 12 |
| R20–R27 | 4, 8 |
| R28, R29 | 8 (Settings), 12 |
| R30–R33 | 9 |
| R40–R41a | 6.1, 6.3, 15.2, 22 |
| R42, R42a | 1, 7, 14, 15.2 |
| R43–R47 | 5.4, 6.1, 7, 11, 15.3 |
| R48 (test mode) | 6.4, 7.2, 10, 12 |
| R49 (Windows can't interrupt a show) | 6.1, 15.2, 15.2a |
| R50–R54 | 10 |
| R60–R61 | 4.5, 4.6, 8 |
| R70 (unpresented hours later) | The builder is a pure function: a later "automatic break" trigger can call it on a timer for unpresented slots without design changes |
| R71 | Not built |
| N0–N6 | 1, 15, 16, 17 |

## Desk check (added 20 Dec 2026)

The NUC server reads Studio A's Forum IP console through the desk bridge (`GET /api/state` on the bridge, read only; config `server.desk`: `url`, `player`, `channel`, `minDb`, `everySec`). Every 2 s it keeps the PC channel's on/off, program routing and fader position, and the loudest Program meter. Readings are kept 14 days. Once each Studio A on-air play is logged, it gets a verdict, kept for good: the play was "down" if for at least half of it the PC channel was off, not sent to program, or below −20 dB. Down sponsor reads and notices are listed on This week and in the weekly report as **Played with the desk down**. They still count as played; the list is for the manager to follow up. The Program meter is kept with each verdict but not yet used to flag silence: what silence reads on it hasn't been measured. Studio B has no bridge.

## Off-site backup to SharePoint (set up 22 Dec 2026)

The off-site folder (`offsiteBackupDir`, `C:\RBM\offsite` on the NUC) is a local staging copy. After each nightly backup the server runs `rclone copy` from it to `offsiteRemote` (`rbmbackup:`, the Documents library of the private SharePoint site RBM Backups, radiobm.sharepoint.com/sites/RBMBackups). Only new or changed files are sent; nothing on SharePoint is deleted, so it keeps every nightly database copy, while the staging folder is pruned like the local backups. A failed upload fails the backup and alerts on Notify. The first upload after a remote is set runs at start-up. rclone's sign-in is a Kaos Scott-Smith delegated login kept in `C:\RBM\rclone.conf` (readable only by rbm-svc and administrators; never commit it); if that account's password is reset or its sessions revoked, uploads fail and alert until `rclone authorize onedrive` is redone. A tighter later option is an Entra app with Sites.Selected for this one site.
