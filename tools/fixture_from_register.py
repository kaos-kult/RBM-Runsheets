#!/usr/bin/env python3
"""Export the provisional register (built from the real 2026 run sheets and
promo library) as a station fixture for the Go simulator and tests.

Development tool only. The production importer (`rbm import`, design section 18)
will read the library and run sheets directly.

Usage: python3 tools/fixture_from_register.py ../rbm-scheduler/Register.xlsx testdata/station.json
"""
import json
import os
import re
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(sys.argv[1])), "."))
from rbmlib.xlsx import as_date, as_hours, read_tables  # noqa: E402

reg, out_path = sys.argv[1], sys.argv[2]
t = read_tables(reg)


def s(v):
    if isinstance(v, float):
        return "%g" % v
    return (v or "").strip() if isinstance(v, str) else ""


def hm(v):
    h = as_hours(v)
    return "%02d:%02d" % (int(h), round((h % 1) * 60))


def norm(x):
    return re.sub(r"[^a-z0-9]", "", x.lower())


# ---------- programmes
progs = []
for p in t["Programmes"]:
    progs.append({"id": s(p["ProgrammeID"]), "name": s(p["Name"]), "weekday": s(p["Day"]),
                  "start": hm(p["Start"]), "end": hm(p["End"]), "studio": "A",
                  "sponsorship": s(p.get("SponsorshipAllowed")).upper() != "N", "promoMode": "auto"})
prog_ids = {p["id"] for p in progs}

# ---------- deals
sponsors = {s(x["SponsorID"]): x for x in t["Sponsors"]}
deals, counts_by_group = [], {}
for c in t["Campaigns"]:
    sp = sponsors.get(s(c["SponsorID"]), {})
    flag = s(sp.get("CountsTowardCap")).upper() or "?"
    counts = flag != "N"  # '?' is counted until management decides (R28 / design 4)
    counts_by_group[s(c["CampaignID"])] = counts
    status = {"active": "active", "paused": "paused", "review": "paused", "ended": "ended"}[s(c["Status"]).lower()]
    split = lambda v: [x.strip() for x in s(v).split(";") if x.strip()]
    deals.append({
        "id": s(c["CampaignID"]), "sponsor": s(c["Name"]), "competitorGroup": s(sp.get("CompetitorGroup")),
        "obligation": s(c["Obligation"]).lower() or "target", "quotaKind": "week",
        "quota": int(float(c["PlaysPerWeek"] or 0)), "status": status,
        "maxPerHour": int(float(c.get("MaxPerHour") or 1)),
        "maxPerProgramme": int(float(c.get("MaxPerProgramme") or 0)),
        "allowedProgrammes": split(c.get("AllowedProgrammes")), "excludedProgrammes": split(c.get("ExcludedProgrammes")),
        "allowedHours": s(c.get("AllowedHours")), "requiredProgrammes": split(c.get("RequiredProgrammes")),
        "eventDates": split(c.get("EventDates")), "leadDays": int(float(c.get("LeadDays") or 0)),
        "counts": counts,
    })
# BMCC: not counted, as on 215 of 221 past sheet rows (decided 27 Nov 2026).
for g, flag in (("CNB", "N"), ("BMCC", "N"), ("ANGLICARE", "N"), ("ROTARY", "N")):
    counts_by_group[g] = flag != "N"

# ---------- which programme uses which own ID (from each programme's latest sheet)
items = t["Programme Items"]
own_by_rec = {}
for it in items:
    if s(it["Item"]).startswith("S0"):
        own_by_rec.setdefault(s(it["Item"]), set()).add(s(it["ProgrammeID"]))


def promo_programme(title):
    """Match a programme promo's title to the programme it advertises."""
    tn = norm(re.sub(r"\b(promo|v\.?\d|in show.*|only|the)\b", "", title, flags=re.I))
    best = None
    for p in progs:
        pn = norm(re.sub(r"\b(the)\b", "", p["name"], flags=re.I))
        if len(pn) >= 5 and (pn[:10] in tn or tn[:10] in pn):
            best = p["id"]
            break
    return best


recs = []
for r in t["Recordings"]:
    if s(r["Status"]).lower() == "retired":
        continue
    rid, group, title = s(r["RecordingID"]), s(r["Group"]), s(r["Title"])
    legacy = int(re.match(r"\d+", s(r["LegacyTrack"])).group())
    rec = {"id": rid, "group": "", "kind": "station_id", "counts": False, "programme": "", "title": title,
           "sourceFile": s(r["SourceFile"]),
           "durationMs": int(round(float(r["Seconds"] or 0) * 1000)), "voice": s(r["Voice"]),
           "variant": "", "status": "approved" if s(r["Status"]).lower() == "approved" else "draft", "weight": 1}
    if group.startswith("C") and group[1:].isdigit():
        rec.update(group=group, kind="sponsorship", counts=counts_by_group.get(group, True))
    elif group in ("CNB", "BMCC", "ANGLICARE", "ROTARY"):
        # Weekly recordings: validity cleared so the simulator can run any week.
        rec.update(group=group, kind="community", counts=counts_by_group[group])
    elif legacy == 1:
        rec.update(group="ACK")
    elif legacy == 3:
        rec.update(group="WELCOME")
    elif legacy in (24, 25, 26, 90, 91):
        rec.update(kind="safety")
    elif 175 <= legacy <= 293:
        users = sorted(own_by_rec.get(rid, []))
        prog = users[0] if users else promo_programme(title)
        if prog:
            rec.update(kind="programme_id", programme=prog)
    elif 113 <= legacy <= 163 or legacy in (85, 86, 88, 301, 302, 303, 304, 305, 306):
        prog = promo_programme(title)
        if prog:
            rec.update(kind="programme_promo", programme=prog)
    recs.append(rec)
rec_by_id = {r["id"]: r for r in recs}

# ---------- due rules from each programme's latest sheet (design 5.1a)
first_of_day = {}
for p in progs:
    if p["weekday"] not in first_of_day or p["start"] < first_of_day[p["weekday"]]["start"]:
        first_of_day[p["weekday"]] = p
first_ids = {p["id"] for p in first_of_day.values()}
rules, seen = [], set()
for it in items:
    pid, item, hour = s(it["ProgrammeID"]), s(it["Item"]), int(float(it["Hour"] or 1))
    r = rec_by_id.get(item)
    if item in ("CNB", "BMCC"):
        rule = ("notice", item)
    elif r and r["group"] in ("ACK", "WELCOME"):
        rule = ("opener", item)
    elif r and (r["title"].lower().startswith("cbaa codes") or r["kind"] == "safety" and "warning" in r["title"].lower()
                and "song" not in r["title"].lower()):
        rule = ("show_start", item)
    else:
        continue
    key = (pid, rule[1])
    if key in seen:
        continue
    seen.add(key)
    rules.append({"id": "R%03d" % (len(rules) + 1), "item": rule[1], "programmes": [pid],
                  "hour": 1 if rule[0] != "notice" else hour, "strength": rule[0],
                  "carryForward": rule[0] == "opener" and pid in first_ids})

station = {"settings": {}, "programmes": progs, "deals": deals, "recordings": recs, "dueRules": rules, "changes": []}
with open(out_path, "w") as fh:
    json.dump(station, fh, indent=1)
kinds = {}
for r in recs:
    kinds[r["kind"]] = kinds.get(r["kind"], 0) + 1
print("programmes %d, deals %d (active %d), recordings %d %s, due rules %d" % (
    len(progs), len(deals), sum(d["status"] == "active" for d in deals), len(recs), kinds, len(rules)))
print("strengths", {k: sum(r["strength"] == k for r in rules) for k in ("show_start", "opener", "notice")})
print("programmes without an own ID:", sorted(p["id"] for p in progs if not any(r["programme"] == p["id"] and r["kind"] == "programme_id" for r in recs)))
print("promos per programme:", sum(r["kind"] == "programme_promo" for r in recs))
