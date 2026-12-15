#!/usr/bin/env python3
"""Summarise a scripts/bench-showcase.sh output directory.

Usage: scripts/bench-showcase.py OUT_DIR [EXTRA_DIR...]
EXTRA_DIRs (for example extra rounds of one setup after flaky runs) are merged into OUT_DIR's runs; the summary
goes to OUT_DIR. "median" is over the runs where every flow passed (a failed flow waits out its timeouts, which
would inflate the time); "median_all_runs" is over every run.
Reads runs.tsv, s1-phases.tsv, memory.tsv and the per-run reports (Maestro junit report.xml, maestro-runner
report.json). Writes OUT_DIR/summary.json (the schema of docs/media/bench-showcase.json) and OUT_DIR/summary.md,
and prints the markdown.
"""
import csv
import json
import os
import statistics
import sys
import xml.etree.ElementTree as ET

SETUPS = ["A", "B", "C", "Cui"]


def med(xs):
    xs = [x for x in xs if x is not None]
    return round(statistics.median(xs), 2) if xs else None


def ratio(a, b):
    return round(a / b, 2) if a and b else None


def flows_of(report_dir):
    """[(name, seconds, passed)] from a run's report, or [] when it has none."""
    rj = os.path.join(report_dir, "report.json")
    rx = os.path.join(report_dir, "report.xml")
    out = []
    if os.path.exists(rj):
        for f in json.load(open(rj)).get("flows", []):
            out.append((f["name"], (f.get("duration") or 0) / 1000.0, f.get("status") == "passed"))
    elif os.path.exists(rx):
        for tc in ET.parse(rx).getroot().iter("testcase"):
            failed = tc.find("failure") is not None or tc.find("error") is not None
            out.append((tc.get("name"), float(tc.get("time") or 0), not failed))
    return out


def main(out_dir, extra_dirs):
    runs = []
    for d in [out_dir] + extra_dirs:
        for r in csv.DictReader(open(os.path.join(d, "runs.tsv")), delimiter="\t"):
            r["source"] = os.path.basename(os.path.normpath(d))
            runs.append(r)
    res = {}
    for r in runs:
        sc = res.setdefault(r["scenario"], {"runs": {}, "per_flow_runs": {}})
        flows = flows_of(r["report"])
        passed = sum(1 for f in flows if f[2])
        sc["runs"].setdefault(r["setup"], []).append({
            "run": int(r["run"]), "source": r["source"], "wall_s": float(r["wall_s"]), "rc": int(r["rc"]),
            "flows_passed": passed, "flows_total": len(flows),
            "runner_peak_rss_mb": round(int(r["runner_peak_rss_kb"]) / 1024, 1) if r["runner_peak_rss_kb"] else None,
        })
        for name, secs, ok_flow in flows:  # per-flow medians count passed flows only
            if ok_flow:
                # The restore/ variant's flows carry "(restored)" in their names: line them up with ui/.
                name = name.replace("logged in (restored):", "logged in:")
                sc["per_flow_runs"].setdefault(name, {}).setdefault(r["setup"], []).append(secs)
        if r["scenario"] == "s3" and r["setup"] == "C":
            save = flows_of(os.path.join(r["report"], "save"))
            sc.setdefault("C_save_flow_s", []).extend(s for _, s, _ in save)

    summary = {}
    for name, sc in sorted(res.items()):
        entry = {}
        ok = lambda x: x["rc"] == 0 and x["flows_total"] > 0 and x["flows_passed"] == x["flows_total"]
        for s in SETUPS:
            if s in sc["runs"]:
                entry[s] = [x["wall_s"] for x in sc["runs"][s]]
        entry["median"] = {s: med([x["wall_s"] for x in sc["runs"][s] if ok(x)]) for s in SETUPS if s in entry}
        entry["median_all_runs"] = {s: med(entry[s]) for s in SETUPS if s in entry}
        entry["passing_runs"] = {s: sum(1 for x in sc["runs"][s] if ok(x)) for s in SETUPS if s in entry}
        m = entry["median"]
        entry["speedup"] = {"A_over_C": ratio(m.get("A"), m.get("C")), "B_over_C": ratio(m.get("B"), m.get("C")),
                            "A_over_B": ratio(m.get("A"), m.get("B"))}
        entry["runs_detail"] = sc["runs"]
        entry["all_passed"] = all(ok(x) for v in sc["runs"].values() for x in v)
        # Per-flow medians: a flow name may appear in A's junit with the same name as in the runner's report.
        pf = {}
        for fname, by in sorted(sc["per_flow_runs"].items()):
            pf[fname] = {s: med(v) for s, v in by.items()}
        entry["per_flow_median_s"] = pf
        if "C_save_flow_s" in sc:
            entry["C_save_flow_median_s"] = med(sc["C_save_flow_s"])
        summary[name] = entry

    ph = os.path.join(out_dir, "s1-phases.tsv")
    if "s1" in summary and os.path.exists(ph):
        rows = list(csv.DictReader(open(ph), delimiter="\t"))
        phases = {}
        for s in ["A", "B", "C"]:
            rs = [r for r in rows if r["setup"] == s]
            if rs:
                phases[s] = {k: med([float(r[k + "_s"]) for r in rs]) for k in ["boot", "install", "suite", "stop"]}
        summary["s1"]["phases_median_s"] = phases

    mem = {"device_host_memory": [], "runner_peak_rss_mb_median": {}}
    for d in [out_dir] + extra_dirs:
        mp = os.path.join(d, "memory.tsv")
        if not os.path.exists(mp):
            continue
        prefix = "" if d == out_dir else os.path.basename(os.path.normpath(d)) + ":"
        for r in csv.DictReader(open(mp), delimiter="\t"):
            mem["device_host_memory"].append({
                "label": prefix + r["label"], "component": r["component"], "pids": r["pids"].split(),
                "rss_gb": round(int(r["rss_kb"]) / 1048576, 2), "footprint_gb": round(int(r["footprint_kb"]) / 1048576, 2),
            })
    for s in SETUPS:
        v = [x["runner_peak_rss_mb"] for sc in ("s2", "s3") if sc in res for x in res[sc]["runs"].get(s, [])
             if x["runner_peak_rss_mb"]]
        if v:
            mem["runner_peak_rss_mb_median"][s] = med(v)
    summary["memory"] = mem

    with open(os.path.join(out_dir, "summary.json"), "w") as f:
        json.dump(summary, f, indent=2)

    md = []
    for name in sorted(k for k in summary if k.startswith("s")):
        e = summary[name]
        md.append(f"## {name}  (all passed: {e['all_passed']})")
        md.append("| Setup | Runs (s) | Median, passing runs (s) | Median, all runs (s) | Flows passed |")
        md.append("|---|---|---|---|---|")
        for s in SETUPS:
            if s in e:
                det = e["runs_detail"][s]
                md.append(f"| {s} | {', '.join(f'{x:.1f}' for x in e[s])} | **{e['median'][s]}** | {e['median_all_runs'][s]} | "
                          f"{', '.join(str(x['flows_passed']) + '/' + str(x['flows_total']) for x in det)} |")
        sp = e["speedup"]
        md.append(f"\nA/C {sp['A_over_C']}x, B/C {sp['B_over_C']}x, A/B {sp['A_over_B']}x\n")
        if e.get("phases_median_s"):
            md.append("| Setup | boot | install | suite | stop |")
            md.append("|---|---|---|---|---|")
            for s, p in e["phases_median_s"].items():
                md.append(f"| {s} | {p['boot']} | {p['install']} | {p['suite']} | {p['stop']} |")
            md.append("")
        if e["per_flow_median_s"]:
            cols = [s for s in SETUPS if s in e]
            md.append("| Flow | " + " | ".join(cols) + " |")
            md.append("|---|" + "---|" * len(cols))
            for fname, v in e["per_flow_median_s"].items():
                md.append(f"| {fname} | " + " | ".join(str(v.get(s, "")) for s in cols) + " |")
            md.append("")
        if "C_save_flow_median_s" in e:
            md.append(f"C one-time save flow (median): {e['C_save_flow_median_s']} s\n")
    md.append("## memory")
    for m in mem["device_host_memory"]:
        md.append(f"- {m['label']} {m['component']}: RSS {m['rss_gb']} GB, footprint {m['footprint_gb']} GB")
    md.append(f"- runner peak RSS median (MB): {mem['runner_peak_rss_mb_median']}")
    text = "\n".join(md) + "\n"
    open(os.path.join(out_dir, "summary.md"), "w").write(text)
    print(text)


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    main(sys.argv[1], sys.argv[2:])
