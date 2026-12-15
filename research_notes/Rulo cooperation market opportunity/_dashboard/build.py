#!/usr/bin/env python3
"""Merge the per-stream findings files into the dashboard's data.json.

Usage: build.py [--note "what changed"]
Reads ../*.findings.json and ../_synthesis.json; writes ./data.json.
A finding without an http(s) source URL is dropped from the register and
counted, so nothing unsourced reaches the page.
"""
import datetime
import json
import pathlib
import re
import sys

HERE = pathlib.Path(__file__).resolve().parent
NOTES = HERE.parent

STREAMS = [
    ("coordination_costs", "Cost of coordination failures"),
    ("agent_adoption_reality", "Agent adoption: deployed vs piloted"),
    ("interop_protocols", "Interoperability protocols and registries"),
    ("incumbent_platforms", "Incumbent platforms and model providers"),
    ("startups_oss_landscape", "Startups and open source"),
    ("verticals_health_construction_supply", "Healthcare, construction, supply chain"),
    ("verticals_finance_services_public_smb", "Finance, professional services, public sector, SMB"),
    ("buying_behaviour_wtp", "Buying behaviour and willingness to pay"),
    ("cooperation_science_proactivity", "Science of cooperation and proactivity"),
    ("redteam_simpler_alternatives", "Red team: is Rulo unnecessary?"),
]
CLASSES = {"observed_problem", "demonstrated_demand", "emerging_opportunity", "speculative"}
STANCES = {"supports", "challenges", "neutral"}
CONF = {"high", "medium", "low"}
URL = re.compile(r"^https?://\S+$")


def norm(value, allowed, default):
    v = str(value or "").strip().lower().replace(" ", "_").replace("-", "_")
    return v if v in allowed else default


def main():
    note = None
    if "--note" in sys.argv:
        note = sys.argv[sys.argv.index("--note") + 1]

    streams, findings, competitors, segments, dropped, seen = [], [], [], [], [], set()
    for sid, title in STREAMS:
        path = NOTES / f"{sid}.findings.json"
        entry = {"id": sid, "title": title, "status": "running", "summary": "", "count": 0}
        if path.exists():
            try:
                doc = json.loads(path.read_text(encoding="utf-8"))
            except Exception as exc:  # a half-written or invalid file stays "running"
                entry["status"] = "invalid"
                entry["summary"] = f"Findings file could not be parsed: {exc}"
                streams.append(entry)
                continue
            entry["status"] = "complete"
            entry["summary"] = str(doc.get("summary", ""))
            for i, f in enumerate(doc.get("findings") or []):
                if not isinstance(f, dict):
                    continue
                url = str(f.get("source_url", "")).strip()
                claim = str(f.get("claim", "")).strip()
                fid = str(f.get("id") or f"{sid}-{i + 1:02d}").strip()
                if fid in seen:
                    fid = f"{sid}:{fid}"
                seen.add(fid)
                if not claim or not URL.match(url):
                    dropped.append({"id": fid, "stream": sid, "claim": claim[:160]})
                    continue
                tags = f.get("tags") or []
                if isinstance(tags, str):
                    tags = [tags]
                findings.append({
                    "id": fid,
                    "stream": sid,
                    "claim": claim,
                    "class": norm(f.get("class"), CLASSES, "speculative"),
                    "stance": norm(f.get("stance"), STANCES, "neutral"),
                    "assumption": str(f.get("assumption") or "none").strip().upper().replace("NONE", "none"),
                    "evidence_type": str(f.get("evidence_type") or "").strip().lower(),
                    "source_title": str(f.get("source_title") or "").strip(),
                    "source_org": str(f.get("source_org") or "").strip(),
                    "source_url": url,
                    "source_date": str(f.get("source_date") or "").strip(),
                    "quote": str(f.get("quote") or "").strip(),
                    "method_note": str(f.get("method_note") or "").strip(),
                    "primary_reached": f.get("primary_reached") is not False,
                    "confidence": norm(f.get("confidence"), CONF, "low"),
                    "confidence_reason": str(f.get("confidence_reason") or "").strip(),
                    "tags": [str(t) for t in tags][:8],
                    "inference": re.sub(r"^\s*INFERENCE:\s*", "", str(f.get("inference") or "")).strip(),
                })
                entry["count"] += 1
            for c in doc.get("competitors") or []:
                if isinstance(c, dict) and c.get("name"):
                    c = {k: (v if isinstance(v, (list, bool)) else str(v or "")) for k, v in c.items()}
                    c["stream"] = sid
                    competitors.append(c)
            for s in doc.get("segments") or []:
                if isinstance(s, dict) and s.get("name"):
                    s = {k: (v if isinstance(v, (list, bool)) else str(v or "")) for k, v in s.items()}
                    s["stream"] = sid
                    segments.append(s)
        streams.append(entry)

    synthesis = None
    spath = NOTES / "_synthesis.json"
    if spath.exists():
        synthesis = json.loads(spath.read_text(encoding="utf-8"))

    now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%MZ")
    logpath = HERE / "changelog.json"
    log = json.loads(logpath.read_text()) if logpath.exists() else []
    if note:
        log.insert(0, {"at": now, "note": note})
        logpath.write_text(json.dumps(log, indent=1))

    data = {
        "updated": now,
        "streams": streams,
        "findings": findings,
        "competitors": competitors,
        "segments": segments,
        "dropped": dropped,
        "synthesis": synthesis,
        "changelog": log,
    }
    (HERE / "data.json").write_text(json.dumps(data, ensure_ascii=False, separators=(",", ":")), encoding="utf-8")
    done = sum(1 for s in streams if s["status"] == "complete")
    print(f"streams complete {done}/{len(streams)}; findings {len(findings)}; dropped {len(dropped)}; "
          f"competitors {len(competitors)}; segments {len(segments)}; synthesis {'yes' if synthesis else 'no'}")
    for s in streams:
        print(f"  {s['status']:9} {s['count']:3}  {s['id']}")
    known = {f["id"] for f in findings}
    if synthesis:
        missing = set()
        for key in ("assumptions", "opportunities", "contradictions"):
            for item in synthesis.get(key) or []:
                for k in ("evidence_ids", "counter_ids"):
                    missing |= {e for e in item.get(k) or [] if e not in known}
        if missing:
            print("  synthesis cites unknown finding ids:", sorted(missing))


if __name__ == "__main__":
    main()
