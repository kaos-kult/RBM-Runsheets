#!/usr/bin/env python3
"""Make the public sample station from the real one.

testdata/station.json is built from the station's provisional register and is
kept out of the public repository (it is git-ignored). This script writes
testdata/station-sample.json: the same programme grid, due rules, settings and
deal shapes, but every sponsor is renamed "Sponsor <deal id>" and their
recordings' titles and file names are replaced to match. Tests and the
simulator use the sample, so they run from a fresh clone.

    python3 tools/anonymise_station.py [testdata/station.json] [testdata/station-sample.json]
"""
import json
import re
import sys

src = sys.argv[1] if len(sys.argv) > 1 else "testdata/station.json"
dst = sys.argv[2] if len(sys.argv) > 2 else "testdata/station-sample.json"

with open(src, encoding="utf-8") as f:
    st = json.load(f)

alias = {}
for d in st["deals"]:
    alias[d["sponsor"]] = "Sponsor " + d["id"]
    d["sponsor"] = alias[d["sponsor"]]
    # Competitor groups name business categories, which could identify sponsors.
    if d.get("competitorGroup"):
        d["competitorGroup"] = "group-" + d["id"]
deal_ids = {d["id"] for d in st["deals"]}

# Recordings belonging to a deal take the deal's alias; several spots for one
# deal are numbered.
seen = {}
for r in st["recordings"]:
    if r.get("group") in deal_ids:
        n = seen[r["group"]] = seen.get(r["group"], 0) + 1
        name = "Sponsor " + r["group"] + (" spot " + str(n) if n > 1 else "")
        m = re.match(r"(\d+ - )", r.get("sourceFile", ""))
        r["title"] = name
        r["sourceFile"] = (m.group(1) if m else "") + name + ".mp3"

# Anything left that still names a sponsor is a mistake: refuse to write it.
# Programme names are public (they're on air), so a show named after its
# sponsor is allowed.
text = json.dumps(st, ensure_ascii=False)
for p in st["programmes"]:
    text = text.replace(p["name"], "")
left = [s for s in alias if s.lower() in text.lower()]
if left:
    sys.exit("sponsor names still present: " + ", ".join(left))

with open(dst, "w", encoding="utf-8") as f:
    json.dump(st, f, indent=1, ensure_ascii=False)
    f.write("\n")
print(f"wrote {dst}: {len(st['deals'])} deals anonymised")
