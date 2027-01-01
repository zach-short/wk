"""Draw the row 19 charts (and the row 47 gate cache charts) and SUMMARY.md from the CSVs in docs/bench/data/.

Python 3 standard library only. Every number in a chart or in SUMMARY.md comes from a CSV
row; nothing is typed here except labels. Run: python3 docs/bench/chart.py
"""

import csv
import html
import math
import os
import statistics
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
DATA = os.environ.get("BENCH_DATA", os.path.join(HERE, "data"))
OUT = os.environ.get("BENCH_OUT", HERE)
MACHINE = "Apple M5 Pro, 15 cores, 64 GiB, APFS"

# Mid-tone colors on a white card, so each chart reads the same on a light or dark page.
CARD = "#ffffff"
BORDER = "#d0d7de"
INK = "#1f2328"
MUTED = "#57606a"
GRID = "#eaeef2"
COLORS = {
    "baseline": "#6e7781",
    "wk_template": "#0969da",
    "wk_sparse": "#0969da",
    "wk_mp2": "#0969da",
    "wk_pool": "#1a7f37",
    "wk_pool_mp2": "#1a7f37",
    "wk_full": "#8250df",
    "wk_cold": "#bc4c00",
    "wk_mp10": "#cf222e",
    "plain": "#bc4c00",
    "slotted": "#0969da",
    "wk_cache": "#bf3989",
    "wk_cache_stale": "#9a6700",
}
LABELS = {
    "baseline": "git worktree add + manual setup",
    "wk_template": "wk new, warm template",
    "wk_sparse": "wk new (sparse)",
    "wk_full": "wk new --full",
    "wk_pool": "wk new, pool slot",
    "wk_cold": "wk new, cold template",
    "wk_mp2": "wk new, max_parallel 2",
    "wk_pool_mp2": "wk new, pool of 4, max_parallel 2",
    "wk_mp10": "wk new, max_parallel 10",
    "plain": "6 plain builds",
    "slotted": "6 builds through wk run --slot heavy (2 places)",
    "wk_cache": "wk new, template cache built at this commit",
    "wk_cache_stale": "wk new, template cache built a day earlier",
}


def read(name):
    path = os.path.join(DATA, name)
    if not os.path.exists(path):
        return []
    with open(path, newline="") as f:
        return list(csv.DictReader(f))


def fnum(v):
    try:
        return float(v)
    except (TypeError, ValueError):
        return None


def readings(rows, column):
    return [v for v in (fnum(r[column]) for r in rows) if v is not None]


def fmt(v, nd=1):
    return f"{v:.{nd}f}"


def caption(rows):
    dates = sorted({r["started_at"][:10] for r in rows if r.get("started_at")})
    commits = sorted({r["wk_commit"] for r in rows if r.get("wk_commit")})
    versions = sorted({r["wk_version"] for r in rows if r.get("wk_version")})
    d = dates[0] if len(dates) == 1 else (f"{dates[0]} to {dates[-1]}" if dates else "")
    built = f" ({', '.join(commits)})" if commits else ""
    return f"{MACHINE}. {d}. wk {', '.join(versions)}{built}. Results hold for this machine only."


class Svg:
    def __init__(self, w, h):
        self.w, self.h, self.parts = w, h, []

    def add(self, s):
        self.parts.append(s)

    def text(self, x, y, s, size=12, color=INK, anchor="start", weight="normal"):
        self.add(
            f'<text x="{x:.1f}" y="{y:.1f}" font-size="{size}" fill="{color}" text-anchor="{anchor}" font-weight="{weight}">{html.escape(str(s))}</text>'
        )

    def rect(self, x, y, w, h, color, rx=0):
        self.add(f'<rect x="{x:.1f}" y="{y:.1f}" width="{max(w, 0):.1f}" height="{max(h, 0):.1f}" fill="{color}" rx="{rx}"/>')

    def line(self, x1, y1, x2, y2, color, width=1, dash=None):
        d = f' stroke-dasharray="{dash}"' if dash else ""
        self.add(f'<line x1="{x1:.1f}" y1="{y1:.1f}" x2="{x2:.1f}" y2="{y2:.1f}" stroke="{color}" stroke-width="{width}"{d}/>')

    def write(self, name, title):
        head = (
            f'<svg xmlns="http://www.w3.org/2000/svg" width="{self.w}" height="{self.h}" viewBox="0 0 {self.w} {self.h}" '
            f'font-family="-apple-system, BlinkMacSystemFont, Segoe UI, Helvetica, Arial, sans-serif" role="img" aria-label="{html.escape(title)}">'
            f"<title>{html.escape(title)}</title>"
            f'<rect x="0.5" y="0.5" width="{self.w - 1}" height="{self.h - 1}" fill="{CARD}" stroke="{BORDER}" rx="6"/>'
        )
        body = head + "".join(self.parts) + "</svg>\n"
        path = os.path.join(OUT, name)
        with open(path, "w") as f:
            f.write(body)
        return path, len(body.encode())


def nice_max(v):
    v = v * 1.04
    for step in (0.5, 1, 2, 5, 10, 20, 25, 50, 100, 200, 250, 500, 1000, 2000, 5000, 10000, 20000, 50000):
        if v / step <= 6:
            return math.ceil(v / step) * step, step
    return v, v / 5


def spread(vals):
    vals = sorted(vals)
    return statistics.median(vals), vals[0], vals[-1]


def chart_a(summary):
    return chart_a_file(
        summary,
        "A.csv",
        ("baseline", "wk_template", "wk_pool", "wk_cold"),
        "A-time-to-first-gate.svg",
        "Scenario A: time to a workspace, then its first two gates",
        "## Scenario A, time to a workspace that passes its first gate\n",
    )


def chart_a_cache(summary):
    r = chart_a_file(
        summary,
        "A-cache.csv",
        ("baseline", "wk_template", "wk_pool", "wk_cache", "wk_cache_stale"),
        "A-cache-first-build.svg",
        "Scenario A with a cloned web build cache (row 34)",
        "## Scenario A with a cloned web/.next/cache (row 34)\n",
    )
    disk_a_cache(summary)
    return r


def ranks(vals):
    order = sorted(range(len(vals)), key=lambda i: vals[i])
    r = [0.0] * len(vals)
    i = 0
    while i < len(order):
        j = i
        while j + 1 < len(order) and vals[order[j + 1]] == vals[order[i]]:
            j += 1
        for k in range(i, j + 1):
            r[order[k]] = (i + j) / 2 + 1
        i = j + 1
    return r


def pearson(x, y):
    mx, my = statistics.fmean(x), statistics.fmean(y)
    sxy = sum((a - mx) * (b - my) for a, b in zip(x, y))
    sxx = sum((a - mx) ** 2 for a in x)
    syy = sum((b - my) ** 2 for b in y)
    return sxy / math.sqrt(sxx * syy) if sxx and syy else 0.0


def trend(rounds, secs):
    """Least-squares slope in s per round, Spearman rho of round against seconds, and the
    one-sided permutation p of a rho at least that high (20000 shuffles, fixed seed)."""
    import random

    mx = statistics.fmean(rounds)
    my = statistics.fmean(secs)
    slope = sum((a - mx) * (b - my) for a, b in zip(rounds, secs)) / sum((a - mx) ** 2 for a in rounds)
    rx, ry = ranks(rounds), ranks(secs)
    rho = pearson(rx, ry)
    rng = random.Random(35)
    ys = list(ry)
    hits = 0
    n = 20000
    for _ in range(n):
        rng.shuffle(ys)
        if pearson(rx, ys) >= rho - 1e-12:
            hits += 1
    return slope, rho, hits / n


A_POOL_WAYS = ("wk_template", "wk_pool")


def a_pool_variants(rows):
    out = []
    for r in rows:
        v = next((f.split("=", 1)[1] for f in r["flag"].split(";") if f.startswith("variant=")), "")
        r["variant"] = v
        if v not in out:
            out.append(v)
    return out


def chart_a_pool(summary):
    rows = read("A-pool.csv")
    if not rows:
        return
    variants = a_pool_variants(rows)
    summary.append("## Scenario A, template and pool arms over 12 rounds (row 35)\n")
    made = None
    for v in variants:
        vr = [r for r in rows if r["variant"] == v]
        rounds = sorted({int(r["run"]) for r in vr})
        get = {(r["way"], int(r["run"]), r["step"]): r for r in vr}
        if v:
            summary.append(f"### Variant: {v}\n")
        summary.append("| Round | Template tsc s | Template build s | Pool tsc s | Pool build s | Pool minus template build s | Slot age at claim s | Fill wait s | load1, template | load1, pool |")
        summary.append("|---|---|---|---|---|---|---|---|---|---|")
        for n in rounds:
            tt, tb, pt, pb = (get.get((w, n, st)) for w in A_POOL_WAYS for st in ("tsc", "build"))
            pr = get.get(("wk_pool", n, "ready"))
            fw = next((f.split("=", 1)[1] for f in (pb or {}).get("flag", "").split(";") if f.startswith("fill_wait=")), "")
            diff = fmt(fnum(pb["seconds"]) - fnum(tb["seconds"]), 2) if pb and tb else ""
            cell = lambda r: r["seconds"] if r else ""
            summary.append(
                f"| {n} | {cell(tt)} | {cell(tb)} | {cell(pt)} | {cell(pb)} | {diff} | {(pr or {}).get('slot_age_s', '')} | {fw} | {(tt or {}).get('load1', '')} | {(pt or {}).get('load1', '')} |"
            )
        summary.append("")
        summary.append("| Way | Step | Rounds | Median s | Min s | Max s | Slope, s per round | Spearman rho, round against s | One-sided p | Non-zero exits |")
        summary.append("|---|---|---|---|---|---|---|---|---|---|")
        for w in A_POOL_WAYS:
            for st in ("ready", "tsc", "build"):
                rs = sorted((r for r in vr if r["way"] == w and r["step"] == st), key=lambda r: int(r["run"]))
                if len(rs) < 3:
                    continue
                x = [int(r["run"]) for r in rs]
                y = [fnum(r["seconds"]) for r in rs]
                med, lo, hi = spread(y)
                slope, rho, pval = trend(x, y)
                fails = sum(1 for r in rs if r["exit"] != "0")
                summary.append(f"| {w} | {st} | {len(rs)} | {fmt(med, 2)} | {fmt(lo, 2)} | {fmt(hi, 2)} | {fmt(slope, 3)} | {fmt(rho, 2)} | {fmt(pval, 3)} | {fails} |")
        for st in ("tsc", "build"):
            pairs = [(n, fnum(get[("wk_pool", n, st)]["seconds"]) - fnum(get[("wk_template", n, st)]["seconds"])) for n in rounds if ("wk_pool", n, st) in get and ("wk_template", n, st) in get]
            if len(pairs) < 3:
                continue
            x = [a for a, _ in pairs]
            y = [b for _, b in pairs]
            med, lo, hi = spread(y)
            slope, rho, pval = trend(x, y)
            summary.append(f"| pool minus template | {st} | {len(pairs)} | {fmt(med, 2)} | {fmt(lo, 2)} | {fmt(hi, 2)} | {fmt(slope, 3)} | {fmt(rho, 2)} | {fmt(pval, 3)} |  |")
        summary.append("")
        if not v:
            made = draw_a_pool(vr, rounds)
    return made


def draw_a_pool(vr, rounds):
    pw, ph, left, top = 380, 240, 50, 70
    svg = Svg(left + pw * 2 + 20, top + ph + 90)
    title = "Scenario A, template and pool arms, by round (row 35)"
    svg.text(20, 28, title, 16, weight="bold")
    svg.text(20, 48, "Each point is one run. The arms alternate within each round, template first.", 11, MUTED)
    for i, (st, head) in enumerate((("tsc", "First web tsc (s)"), ("build", "First web build (s)"))):
        x0 = left + i * pw
        pts = {w: [(int(r["run"]), fnum(r["seconds"])) for r in vr if r["way"] == w and r["step"] == st] for w in A_POOL_WAYS}
        vals = [v for p in pts.values() for _, v in p]
        lo_v = min(vals)
        vmax, tick = nice_max(max(vals))
        vmin = math.floor(lo_v * 0.9 / tick) * tick
        y_of = lambda v: top + ph - (v - vmin) / (vmax - vmin) * ph
        x_of = lambda n: x0 + 10 + (n - rounds[0]) / max(rounds[-1] - rounds[0], 1) * (pw - 70)
        svg.text(x0 + (pw - 40) / 2, top - 8, head, 12, anchor="middle", weight="bold")
        t = vmin
        while t <= vmax + 1e-9:
            svg.line(x0, y_of(t), x0 + pw - 40, y_of(t), GRID)
            svg.text(x0 - 4, y_of(t) + 4, fmt(t, 0 if tick >= 1 else 1), 10, MUTED, "end")
            t += tick
        for n in rounds:
            svg.text(x_of(n), top + ph + 16, str(n), 10, MUTED, "middle")
        svg.text(x0 + (pw - 40) / 2, top + ph + 32, "Round", 10, MUTED, "middle")
        for w, p in pts.items():
            p = sorted(p)
            for (a, b), (c, d) in zip(p, p[1:]):
                svg.line(x_of(a), y_of(b), x_of(c), y_of(d), COLORS[w], 1.5)
            for a, b in p:
                svg.add(f'<circle cx="{x_of(a):.1f}" cy="{y_of(b):.1f}" r="3" fill="{COLORS[w]}"/>')
    ly = top + ph + 56
    for j, w in enumerate(A_POOL_WAYS):
        lx = 20 + j * 300
        svg.rect(lx, ly - 10, 12, 12, COLORS[w], 2)
        svg.text(lx + 18, ly, LABELS[w], 12)
    svg.text(20, svg.h - 12, caption(vr), 10, MUTED)
    return svg.write("A-pool-by-round.svg", title)


def disk_a_cache(summary):
    rows = read("A-cache.csv")
    if not rows:
        return
    tpl = [r for r in rows if r["way"] == "template"]
    if tpl:
        summary.append("| Template | web/.next/cache, MiB by du |")
        summary.append("|---|---|")
        for r in tpl:
            kb = int(r["flag"].split("du_kb=")[1])
            summary.append(f"| {r['step'].replace('cache_kb_', '')} | {fmt(kb / 1024)} |")
        summary.append("")
    stale = sorted({f for r in rows if r["way"] == "wk_cache_stale" for f in r["flag"].split(";") if f.startswith(("cache_from=", "behind=", "age_h="))})
    if stale:
        summary.append(f"The stale arm's cache: {', '.join(stale)}.\n")
    disk = [r for r in rows if r["step"].startswith("disk_")]
    if not disk:
        return
    summary.append("### Disk for one set of 10, by df\n")
    summary.append("| Way | Step | MiB per workspace | Seconds for 10 | Failures | load1 at start |")
    summary.append("|---|---|---|---|---|---|")
    for r in disk:
        mib = (int(r["df_free_kb_before"]) - int(r["df_free_kb_after"])) / 1024
        per = mib if r["step"] == "disk_drift" else mib / 10
        label = "drift in 60 s, MiB in all" if r["step"] == "disk_drift" else r["step"].replace("disk_", "")
        summary.append(f"| {r['way']} | {label} | {fmt(per)} | {r['seconds']} | {r['exit']} | {r['load1']} |")
    summary.append("\nA negative figure means df showed more free space after the step than before it. trim10 removes web/.next/cache in each workspace, as trim_after does after a slotted build.\n")


def chart_a_file(summary, csv_name, way_order, out_name, heading, summary_heading):
    rows = read(csv_name)
    if not rows:
        return
    ways = [w for w in way_order if any(r["way"] == w for r in rows)]
    steps = [("ready", "Ready (s)"), ("tsc", "First web tsc (s)"), ("build", "First web build (s)")]
    pw, ph, left, top = 250, 260, 50, 70
    legend_rows = (len(ways) + 1) // 2
    svg = Svg(left + pw * 3 + 30, top + ph + 84 + legend_rows * 18)
    svg.text(20, 28, heading, 16, weight="bold")
    svg.text(20, 48, "Bar: median of runs 2 to 5 (runs 1 to 3 for the cold template). Whisker: lowest to highest of those runs. Ring: run 1.", 11, MUTED)
    summary.append(summary_heading)
    summary.append("| Way | Step | Runs | Median s | Min s | Max s | Run 1 s | Non-zero exits |")
    summary.append("|---|---|---|---|---|---|---|---|")
    for i, (step, title) in enumerate(steps):
        x0 = left + i * pw
        sel = {}
        for w in ways:
            rs = [r for r in rows if r["way"] == w and r["step"] == step]
            first = [fnum(r["seconds"]) for r in rs if "first_run" in r["flag"]]
            rest = [fnum(r["seconds"]) for r in rs if "first_run" not in r["flag"]]
            if w == "wk_cold":
                rest = [fnum(r["seconds"]) for r in rs]
                first = []
            fails = sum(1 for r in rs if r["exit"] != "0")
            if rest:
                sel[w] = (spread(rest), first[0] if first else None, len(rs), fails)
        top_v = max([v[0][2] for v in sel.values()] + [v[1] for v in sel.values() if v[1]] + [1])
        vmax, tick = nice_max(top_v)
        svg.text(x0 + (pw - 40) / 2, top - 8, title, 12, anchor="middle", weight="bold")
        y_of = lambda v: top + ph - v / vmax * ph
        t = 0
        while t <= vmax + 1e-9:
            svg.line(x0, y_of(t), x0 + pw - 40, y_of(t), GRID)
            svg.text(x0 - 4, y_of(t) + 4, fmt(t, 0 if tick >= 1 else 1), 10, MUTED, "end")
            t += tick
        bw = (pw - 60) / max(len(ways), 1)
        for j, w in enumerate(ways):
            if w not in sel:
                continue
            (med, lo, hi), first, n, fails = sel[w]
            bx = x0 + 10 + j * bw
            svg.rect(bx, y_of(med), bw - 8, top + ph - y_of(med), COLORS[w], 2)
            cx = bx + (bw - 8) / 2
            svg.line(cx, y_of(lo), cx, y_of(hi), INK, 1.2)
            svg.line(cx - 4, y_of(lo), cx + 4, y_of(lo), INK, 1.2)
            svg.line(cx - 4, y_of(hi), cx + 4, y_of(hi), INK, 1.2)
            if first is not None:
                svg.add(f'<circle cx="{cx:.1f}" cy="{y_of(first):.1f}" r="3.5" fill="none" stroke="{INK}" stroke-width="1.2"/>')
            svg.text(cx, y_of(hi) - 6, fmt(med, 1 if med < 100 else 0), 10, INK, "middle")
            summary.append(f"| {w} | {step} | {n} | {fmt(med, 2)} | {fmt(lo, 2)} | {fmt(hi, 2)} | {fmt(first, 2) if first is not None else ''} | {fails} |")
    ly = top + ph + 30
    for j, w in enumerate(ways):
        lx = 20 + (j % 2) * 380
        yy = ly + (j // 2) * 18
        svg.rect(lx, yy - 10, 12, 12, COLORS[w], 2)
        svg.text(lx + 18, yy, LABELS[w], 12)
    svg.text(20, svg.h - 14, caption(rows), 10, MUTED)
    summary.append("")
    return svg.write(out_name, heading if csv_name != "A.csv" else "Scenario A: time to a workspace and its first gates")


def chart_b(summary):
    rows = read("B.csv")
    if not rows:
        return
    ways = [w for w in ("baseline", "wk_sparse", "wk_full") if any(r["way"] == w for r in rows)]
    per = {}
    summary.append("## Scenario B, disk per workspace by df\n")
    summary.append("| Way | Sets kept | MiB per workspace, median | Min | Max | Drift MiB per minute, max | Failed creates | Seconds for 10, median |")
    summary.append("|---|---|---|---|---|---|---|---|")
    for w in ways:
        sets = {}
        for r in rows:
            if r["way"] != w:
                continue
            sets.setdefault(r["run"], []).append(r)
        mbs, drifts, secs, fails = [], [], [], 0
        for run, rs in sets.items():
            makes = [r for r in rs if r["step"] == "make10"]
            last = makes[-1]
            mbs.append((int(last["df_free_kb_before"]) - int(last["df_free_kb_after"])) / 1024 / 10)
            secs.append(fnum(last["seconds"]))
            fails += int(last["exit"])
            for d in rs:
                if d["step"] == "drift":
                    drifts.append(abs(int(d["df_free_kb_before"]) - int(d["df_free_kb_after"])) / 1024)
        per[w] = spread(mbs)
        med, lo, hi = per[w]
        summary.append(f"| {w} | {len(mbs)} | {fmt(med)} | {fmt(lo)} | {fmt(hi)} | {fmt(max(drifts))} | {fails} | {fmt(statistics.median(secs))} |")
    summary.append("\nThe threshold `max_mb_per_workspace` is 120 MB, which is 114.4 MiB. df -k counts 1,024-byte blocks, so these figures are MiB.\n")
    left, top, bh, gap, pw = 250, 70, 34, 16, 480
    svg = Svg(left + pw + 60, top + len(ways) * (bh + gap) + 80)
    svg.text(20, 28, "Scenario B: real disk per extra workspace (df, not du)", 16, weight="bold")
    svg.text(20, 48, "Bar: median MiB per workspace over 3 sets of 10. Whisker: lowest to highest set. Dashed line: the 120 MB (114.4 MiB) threshold.", 11, MUTED)
    vmax, tick = nice_max(max(max(v[2] for v in per.values()), 120e6 / 2**20))
    x_of = lambda v: left + v / vmax * pw
    t = 0
    base_y = top + len(ways) * (bh + gap)
    while t <= vmax + 1e-9:
        svg.line(x_of(t), top - 4, x_of(t), base_y, GRID)
        svg.text(x_of(t), base_y + 16, fmt(t, 0), 10, MUTED, "middle")
        t += tick
    for j, w in enumerate(ways):
        med, lo, hi = per[w]
        y = top + j * (bh + gap)
        svg.text(left - 8, y + bh / 2 + 4, LABELS[w], 12, INK, "end")
        svg.rect(left, y, x_of(med) - left, bh, COLORS[w], 2)
        svg.line(x_of(lo), y + bh / 2, x_of(hi), y + bh / 2, INK, 1.2)
        svg.text(x_of(max(hi, med)) + 6, y + bh / 2 + 4, f"{fmt(med, 0)} MiB", 11)
    svg.line(x_of(120e6 / 2**20), top - 4, x_of(120e6 / 2**20), base_y, INK, 1, "4 3")
    svg.text(left + pw / 2, base_y + 34, "MiB of df free space used per workspace", 11, MUTED, "middle")
    svg.text(20, svg.h - 14, caption(rows), 10, MUTED)
    return svg.write("B-disk-per-workspace.svg", "Scenario B: disk per workspace")


def chart_c(summary):
    rows = read("C.csv")
    if not rows:
        return
    ways = [w for w in ("baseline", "wk_mp2", "wk_pool_mp2", "wk_mp10") if any(r["way"] == w for r in rows)]
    summary.append("## Scenario C, a burst of 10\n")
    summary.append("| Way | Bursts | Wall to last ready, median s | Min | Max | Job time, median s | Failed jobs | Bursts over 60 s |")
    summary.append("|---|---|---|---|---|---|---|---|")
    pick = {}
    for w in ways:
        walls = {r["run"]: fnum(r["seconds"]) for r in rows if r["way"] == w and r["step"] == "wall"}
        jobs = [r for r in rows if r["way"] == w and r["step"].startswith("job")]
        med, lo, hi = spread(list(walls.values()))
        fails = sum(1 for r in jobs if r["exit"] != "0")
        summary.append(
            f"| {w} | {len(walls)} | {fmt(med, 2)} | {fmt(lo, 2)} | {fmt(hi, 2)} | {fmt(statistics.median(fnum(r['seconds']) for r in jobs), 2)} | {fails} | {sum(1 for v in walls.values() if v > 60)} |"
        )
        run = sorted(walls, key=lambda k: (walls[k], k))[len(walls) // 2]
        pick[w] = (run, walls[run], [r for r in jobs if r["run"] == run])
    summary.append("\nThe threshold is `burst_max_seconds = 60` for `burst_size = 10`.\n")
    left, top, lane, pw = 250, 70, 9, 520
    ph = 10 * lane + 18
    svg = Svg(left + pw + 40, top + len(ways) * (ph + 12) + 70)
    svg.text(20, 28, "Scenario C: ten workspaces asked for in the same second", 16, weight="bold")
    svg.text(20, 48, "Each line is one workspace, from its request to ready. The burst shown is the median one of 5 by wall time.", 11, MUTED)
    vmax, tick = nice_max(max(v[1] for v in pick.values()))
    x_of = lambda v: left + v / vmax * pw
    base_y = top + len(ways) * (ph + 12)
    t = 0
    while t <= vmax + 1e-9:
        svg.line(x_of(t), top - 4, x_of(t), base_y, GRID)
        svg.text(x_of(t), base_y + 16, fmt(t, 0), 10, MUTED, "middle")
        t += tick
    for j, w in enumerate(ways):
        run, wall, jobs = pick[w]
        y0 = top + j * (ph + 12)
        svg.text(left - 8, y0 + ph / 2, LABELS[w], 12, INK, "end")
        svg.text(left - 8, y0 + ph / 2 + 15, f"last ready at {fmt(wall)} s", 11, MUTED, "end")
        for k, r in enumerate(sorted(jobs, key=lambda r: int(r["step"][3:]))):
            off = fnum(r["flag"].split("start_offset=")[1].split(";")[0])
            sec = fnum(r["seconds"])
            y = y0 + 6 + k * lane
            color = COLORS[w] if r["exit"] == "0" else "#cf222e"
            svg.line(x_of(off), y, x_of(off + sec), y, color, 5)
    svg.text(left + pw / 2, base_y + 34, "seconds from the burst start", 11, MUTED, "middle")
    svg.text(20, svg.h - 14, caption(rows), 10, MUTED)
    return svg.write("C-burst-timeline.svg", "Scenario C: burst timeline")


def chart_d(summary):
    rows = read("D.csv")
    samples = read("D-samples.csv")
    if not rows or not samples:
        return
    total_mb = 65536
    summary.append("## Scenario D, six web builds at once\n")
    summary.append("Build seconds run from the request to the end, so a slotted build includes its wait for a place.\n")
    summary.append("| Way | Run | Wall s | Build s, median | Failed builds | Free MB at start | Lowest free MB | Largest drop MB | Swap MB at start | Peak swap MB | Lowest memory_pressure free % | Peak load1 | Flag |")
    summary.append("|---|---|---|---|---|---|---|---|---|---|---|---|---|")
    for w in ("plain", "slotted"):
        for run in sorted({r["run"] for r in rows if r["way"] == w}):
            rs = [r for r in rows if r["way"] == w and r["run"] == run]
            wall = next(r for r in rs if r["step"] == "wall")
            builds = [r for r in rs if r["step"].startswith("build")]
            ss = [s for s in samples if s["way"] == w and s["run"] == run]
            frees = [fnum(s["free_mb"]) for s in ss]
            swaps = [fnum(s["swap_mb"]) or 0 for s in ss]
            mps = [fnum(s["mem_free_pct"]) for s in ss if fnum(s["mem_free_pct"]) is not None]
            loads = readings(ss, "load1")
            bsecs = [fnum(r["seconds"]) for r in builds if fnum(r["seconds"]) is not None]
            summary.append(
                f"| {w} | {run} | {fmt(fnum(wall['seconds']))} | {fmt(statistics.median(bsecs)) if bsecs else ''} | {sum(1 for r in builds if r['exit'] != '0')} | {fmt(frees[0], 0)} | {fmt(min(frees), 0)} | {fmt(frees[0] - min(frees), 0)} | {fmt(swaps[0], 0)} | {fmt(max(swaps), 0)} | {fmt(min(mps), 0) if mps else ''} | {fmt(max(loads), 2) if loads else ''} | {wall['flag']} |"
            )
    summary.append("")
    left, top, pw, ph = 70, 70, 640, 280
    svg = Svg(left + pw + 40, top + ph + 110)
    svg.text(20, 28, "Scenario D: memory in use while six web builds start together", 16, weight="bold")
    svg.text(20, 48, "Used = 64 GiB minus free, inactive and speculative pages (vm_stat), sampled each second. 3 runs per way.", 11, MUTED)
    tmax = max(fnum(s["t"]) for s in samples)
    xmax, xt = nice_max(tmax)
    used = [total_mb - fnum(s["free_mb"]) for s in samples]
    ymax = total_mb
    ytick = 8192
    x_of = lambda v: left + v / xmax * pw
    y_of = lambda v: top + ph - v / ymax * ph
    t = 0
    while t <= ymax:
        svg.line(left, y_of(t), left + pw, y_of(t), GRID)
        svg.text(left - 6, y_of(t) + 4, f"{t // 1024} GiB", 10, MUTED, "end")
        t += ytick
    t = 0
    while t <= xmax + 1e-9:
        svg.text(x_of(t), top + ph + 16, fmt(t, 0), 10, MUTED, "middle")
        t += xt
    for w in ("plain", "slotted"):
        for run in sorted({s["run"] for s in samples if s["way"] == w}):
            ss = [s for s in samples if s["way"] == w and s["run"] == run]
            pts = " ".join(f"{x_of(fnum(s['t'])):.1f},{y_of(total_mb - fnum(s['free_mb'])):.1f}" for s in ss)
            svg.add(f'<polyline points="{pts}" fill="none" stroke="{COLORS[w]}" stroke-width="1.6" stroke-opacity="0.85"/>')
    svg.text(left + pw / 2, top + ph + 34, "seconds from the start of the run", 11, MUTED, "middle")
    for j, w in enumerate(("plain", "slotted")):
        lx = left + j * 330
        svg.rect(lx, top + ph + 48, 12, 12, COLORS[w], 2)
        svg.text(lx + 18, top + ph + 58, LABELS[w], 12)
    svg.text(20, svg.h - 14, caption(rows), 10, MUTED)
    return svg.write("D-memory-during-builds.svg", "Scenario D: memory during six builds")


def sign_p(wins, n):
    """One-sided sign test: the chance of at least `wins` of `n` paired rounds by coin flips."""
    return sum(math.comb(n, k) for k in range(wins, n + 1)) / 2**n if n else 1.0


def machine_caption(rows, extra=""):
    dates = sorted({r["started_at"][:10] for r in rows if r.get("started_at")})
    versions = sorted({r["wk_version"] for r in rows if r.get("wk_version")})
    d = dates[0] if len(dates) == 1 else (f"{dates[0]} to {dates[-1]}" if dates else "")
    return f"{d}. wk {', '.join(versions)}.{extra} Results hold for the machine named on each panel only."


def c_parallel_stats(rows):
    """{(machine, burst): {mp: {round: wall}}} and job rows, from C-parallel.csv."""
    walls, jobs = {}, {}
    for r in rows:
        key = (r["machine"], int(r["burst"]))
        mp = int(r["max_parallel"])
        if r["step"] == "wall":
            walls.setdefault(key, {}).setdefault(mp, {})[int(r["run"])] = fnum(r["seconds"])
        elif r["step"].startswith("job"):
            jobs.setdefault(key, {}).setdefault(mp, []).append(r)
    return walls, jobs


def chart_c_parallel(summary):
    rows = read("C-parallel.csv")
    if not rows:
        return
    walls, jobs = c_parallel_stats(rows)
    keys = sorted(walls, key=lambda k: (k[0], k[1]))
    summary.append("## Scenario C, new.max_parallel by burst size (row 36)\n")
    summary.append("Pool empty, so every workspace comes from the template. Wall: from the burst start to the last workspace ready. Against 2: the rounds in which this value's wall was lower than the wall at 2 in the same round, and the one-sided sign-test p of that count; the reverse p tests for slower.\n")
    summary.append("| Machine | Burst | max_parallel | Bursts | Wall, median s | Min s | Max s | Job time, median s | Failed jobs | Faster than 2, rounds | p, faster | p, slower |")
    summary.append("|---|---|---|---|---|---|---|---|---|---|---|---|")
    for key in keys:
        base = walls[key].get(2, {})
        for mp in sorted(walls[key]):
            ws = walls[key][mp]
            med, lo, hi = spread(list(ws.values()))
            js = jobs.get(key, {}).get(mp, [])
            jmed = statistics.median(fnum(r["seconds"]) for r in js) if js else 0
            fails = sum(1 for r in js if r["exit"] != "0")
            if mp == 2 or not base:
                vs = ("", "", "")
            else:
                pairs = [(ws[n], base[n]) for n in ws if n in base]
                win = sum(1 for a, b in pairs if a < b)
                lose = sum(1 for a, b in pairs if a > b)
                vs = (f"{win} of {len(pairs)}", fmt(sign_p(win, len(pairs)), 3), fmt(sign_p(lose, len(pairs)), 3))
            summary.append(f"| {key[0]} | {key[1]} | {mp} | {len(ws)} | {fmt(med, 2)} | {fmt(lo, 2)} | {fmt(hi, 2)} | {fmt(jmed, 2)} | {fails} | {vs[0]} | {vs[1]} | {vs[2]} |")
    summary.append("\nThe threshold is `burst_max_seconds = 60` for `burst_size = 10`.\n")
    cols = 2
    pw, ph, left, top = 330, 220, 60, 80
    nrows = math.ceil(len(keys) / cols)
    svg = Svg(left + cols * (pw + 50), top + nrows * (ph + 70) + 30)
    title = "Scenario C: time to the last workspace by new.max_parallel (row 36)"
    svg.text(20, 28, title, 16, weight="bold")
    svg.text(20, 48, "Dot: one burst, pool empty. Bar: the median. Lower is better. The value 2 is the code default.", 11, MUTED)
    for i, key in enumerate(keys):
        x0 = left + (i % cols) * (pw + 50)
        y0 = top + (i // cols) * (ph + 70)
        mps = sorted(walls[key])
        vals = [v for m in mps for v in walls[key][m].values()]
        vmax, tick = nice_max(max(vals))
        y_of = lambda v: y0 + ph - v / vmax * ph
        svg.text(x0, y0 - 6, f"{key[0]}, burst of {key[1]}", 12, weight="bold")
        t = 0
        while t <= vmax + 1e-9:
            svg.line(x0, y_of(t), x0 + pw, y_of(t), GRID)
            svg.text(x0 - 4, y_of(t) + 4, fmt(t, 0 if tick >= 1 else 1), 10, MUTED, "end")
            t += tick
        bw = pw / len(mps)
        for j, mp in enumerate(mps):
            cx = x0 + bw * (j + 0.5)
            ws = sorted(walls[key][mp].items())
            med = statistics.median(v for _, v in ws)
            color = "#0969da" if mp == 2 else "#cf222e"
            svg.line(cx - bw * 0.3, y_of(med), cx + bw * 0.3, y_of(med), color, 3)
            for k, (_, v) in enumerate(ws):
                jx = cx - bw * 0.2 + (bw * 0.4) * (k / max(len(ws) - 1, 1))
                svg.add(f'<circle cx="{jx:.1f}" cy="{y_of(v):.1f}" r="2.5" fill="{color}" fill-opacity="0.55"/>')
            svg.text(cx, y_of(med) - 7, fmt(med, 2), 10, INK, "middle")
            svg.text(cx, y0 + ph + 16, str(mp), 10, MUTED, "middle")
        svg.text(x0 + pw / 2, y0 + ph + 32, "new.max_parallel; seconds to the last ready", 10, MUTED, "middle")
    svg.text(20, svg.h - 12, machine_caption(rows), 10, MUTED)
    return svg.write("C-parallel.svg", title)


def d_arm_order(arms):
    return sorted(arms, key=lambda a: (0, 0) if a == "plain" else (1, int(a[3:])))


def d_capacity_stats(rows, samples):
    """{(machine, builds): {arm: dict}} with walls, build medians, lowest free and the flags."""
    out = {}
    for r in rows:
        if r["step"] != "wall":
            continue
        key = (r["machine"], int(r["builds"]))
        a = out.setdefault(key, {}).setdefault(r["way"], {"walls": [], "stopped": [], "skipped": 0, "runs": [], "fails": 0, "builds": []})
        if "skipped_after_stop" in r["flag"]:
            a["skipped"] += 1
            continue
        if "stopped=" in r["flag"]:
            a["stopped"].append((r["run"], next(f for f in r["flag"].split(";") if f.startswith("stopped="))[8:]))
        else:
            a["walls"].append(fnum(r["seconds"]))
        a["runs"].append(r["run"])
    for r in rows:
        if r["step"].startswith("build"):
            key = (r["machine"], int(r["builds"]))
            a = out[key][r["way"]]
            if r["exit"] != "0" and "stopped=" not in r["flag"]:
                a["fails"] += 1
            if fnum(r["seconds"]) is not None and "stopped=" not in r["flag"]:
                a["builds"].append(fnum(r["seconds"]))
    for s in samples:
        key = (s["machine"], int(s["builds"]))
        a = out.get(key, {}).get(s["way"])
        if a is None:
            continue
        run = a.setdefault("by_run", {}).setdefault(s["run"], [])
        run.append(s)
    for key, arms in out.items():
        for a in arms.values():
            free0, low, drop, mpl, sw0, swmax = [], [], [], [], [], []
            for ss in a.get("by_run", {}).values():
                fr = [fnum(s["free_mb"]) for s in ss]
                sw = readings(ss, "swap_mb")
                mp = [fnum(s["mem_free_pct"]) for s in ss if fnum(s["mem_free_pct"]) is not None]
                free0.append(fr[0])
                low.append(min(fr))
                drop.append(fr[0] - min(fr))
                if sw:
                    sw0.append(sw[0])
                    swmax.append(max(sw) - sw[0])
                if mp:
                    mpl.append(min(mp))
            a["low_free"] = min(low) if low else None
            a["max_drop"] = max(drop) if drop else None
            a["low_pct"] = min(mpl) if mpl else None
            a["swap_growth"] = max(swmax) if swmax else None
            a["swap_start"] = max(sw0) if sw0 else None
    return out


def chart_d_capacity(summary):
    rows = read("D-capacity.csv")
    samples = read("D-capacity-samples.csv")
    if not rows or not samples:
        return
    stats = d_capacity_stats(rows, samples)
    keys = sorted(stats)
    summary.append("## Scenario D, the heavy slot capacity (row 36)\n")
    summary.append("Cold web builds started together, plain or through `wk run --slot heavy` at each capacity. Free MB is free, inactive and speculative pages from vm_stat, sampled each second; the lowest is over every run of the arm. Swap growth is from each run's start. The stop rule reads swap used, not its growth, so a run that starts with swap over the limit is stopped at its first sample.\n")
    summary.append("| Machine | Builds | Arm | Runs kept | Wall, median s | Min s | Max s | Build s, median | Failed builds | Lowest free MB | Largest drop MB | Lowest memory_pressure free % | Largest swap growth MB | Swap at run start, highest MB | Stopped | Skipped after a stop |")
    summary.append("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|")
    for key in keys:
        for arm in d_arm_order(stats[key]):
            a = stats[key][arm]
            if a["walls"]:
                med, lo, hi = spread(a["walls"])
                wcells = f"{fmt(med, 1)} | {fmt(lo, 1)} | {fmt(hi, 1)}"
            else:
                wcells = " |  | "
            bmed = fmt(statistics.median(a["builds"]), 1) if a["builds"] else ""
            st = "; ".join(f"run {r}: {why}" for r, why in a["stopped"])
            nz = lambda v, nd=0: fmt(v, nd) if v is not None else ""
            summary.append(f"| {key[0]} | {key[1]} | {arm} | {len(a['walls'])} | {wcells} | {bmed} | {a['fails']} | {nz(a['low_free'])} | {nz(a['max_drop'])} | {nz(a['low_pct'])} | {nz(a['swap_growth'])} | {nz(a['swap_start'])} | {st} | {a['skipped']} |")
    summary.append("")
    pw, ph, left, top = 300, 200, 70, 80
    svg = Svg(left + 2 * (pw + 70), top + len(keys) * (ph + 80) + 30)
    title = "Scenario D: wall time and lowest free memory by heavy capacity (row 36)"
    svg.text(20, 28, title, 16, weight="bold")
    svg.text(20, 48, "Left: wall time of the whole run, median bar, lowest to highest whisker. Right: lowest free MB seen in any run. Hatched: a run was stopped.", 11, MUTED)
    for i, key in enumerate(keys):
        y0 = top + i * (ph + 80)
        arms = d_arm_order(stats[key])
        for p, (head, getter) in enumerate((("Wall time (s)", lambda a: a["walls"]), ("Lowest free memory (MB)", lambda a: [a["low_free"]] if a["low_free"] is not None else []))):
            x0 = left + p * (pw + 70)
            vals = [v for a in arms for v in getter(stats[key][a])]
            if not vals:
                continue
            vmax, tick = nice_max(max(vals))
            y_of = lambda v: y0 + ph - v / vmax * ph
            svg.text(x0, y0 - 6, f"{key[0]}, {key[1]} builds: {head}", 12, weight="bold")
            t = 0
            while t <= vmax + 1e-9:
                svg.line(x0, y_of(t), x0 + pw, y_of(t), GRID)
                svg.text(x0 - 4, y_of(t) + 4, fmt(t, 0), 10, MUTED, "end")
                t += tick
            bw = pw / len(arms)
            for j, arm in enumerate(arms):
                a = stats[key][arm]
                v = getter(a)
                bx = x0 + j * bw + 4
                color = COLORS["plain"] if arm == "plain" else COLORS["slotted"]
                if v:
                    med, lo, hi = spread(v)
                    svg.rect(bx, y_of(med), bw - 8, y0 + ph - y_of(med), color, 2)
                    cx = bx + (bw - 8) / 2
                    if hi > lo:
                        svg.line(cx, y_of(lo), cx, y_of(hi), INK, 1.2)
                    svg.text(cx, y_of(hi) - 6, fmt(med, 0), 10, INK, "middle")
                if a["stopped"]:
                    svg.text(bx + (bw - 8) / 2, y0 + ph - 6, "stopped", 9, "#cf222e", "middle", "bold")
                svg.text(bx + (bw - 8) / 2, y0 + ph + 16, "plain" if arm == "plain" else f"heavy {arm[3:]}", 10, MUTED, "middle")
    svg.text(20, svg.h - 12, machine_caption(rows), 10, MUTED)
    return svg.write("D-capacity.svg", title)


def c_parallel_verdicts(walls):
    """{(machine, burst): {mp: "faster" | "slower" | ""}} against 2, by the sign test of METHOD.md."""
    out = {}
    for key, by_mp in walls.items():
        base = by_mp.get(2, {})
        for mp, ws in by_mp.items():
            if mp == 2 or not base:
                continue
            pairs = [(ws[n], base[n]) for n in ws if n in base]
            win = sum(1 for a, b in pairs if a < b)
            lose = sum(1 for a, b in pairs if a > b)
            v = "faster" if sign_p(win, len(pairs)) < 0.05 else ("slower" if sign_p(lose, len(pairs)) < 0.05 else "")
            out.setdefault(key, {})[mp] = v
    return out


def recommend_row36(summary):
    """Apply the two reading rules that METHOD.md (row 36 section) fixed before the run."""
    crows = read("C-parallel.csv")
    drows = read("D-capacity.csv")
    samples = read("D-capacity-samples.csv")
    if not crows and not drows:
        return
    summary.append("## Row 36: the values the fixed rules give\n")
    summary.append("Computed by `chart.py` with the rules written in `METHOD.md` (row 36 section) before the first timed run.\n")
    if crows:
        walls, _ = c_parallel_stats(crows)
        verdicts = c_parallel_verdicts(walls)
        summary.append("| Machine | Burst | max_parallel | Against 2 |")
        summary.append("|---|---|---|---|")
        for key in sorted(verdicts):
            for mp in sorted(verdicts[key]):
                summary.append(f"| {key[0]} | {key[1]} | {mp} | {verdicts[key][mp] or 'no difference'} |")
        summary.append("")
        machines = sorted({k[0] for k in walls})
        slower4 = {mp for k, v in verdicts.items() if k[1] == 4 for mp, s in v.items() if s == "slower"}
        for m in machines:
            v10 = verdicts.get((m, 10), {})
            cands = [mp for mp, s in v10.items() if s == "faster" and mp not in slower4]
            if not cands:
                pick, why = 2, "no value is faster than 2 at the burst of 10 without being slower at the burst of 4"
            else:
                meds = {mp: statistics.median(walls[(m, 10)][mp].values()) for mp in cands}
                best = min(meds.values())
                ties = sorted(mp for mp in cands if meds[mp] <= best * 1.02)
                pick = ties[0]
                why = f"faster than 2 at the burst of 10: {', '.join(str(c) for c in sorted(cands))}; lowest median wall {fmt(best, 2)} s; within 2 percent of it: {', '.join(str(t) for t in ties)}"
            summary.append(f"- {m}: `new.max_parallel = {pick}` ({why}).")
        summary.append("")
    if drows and samples:
        stats = d_capacity_stats(drows, samples)
        for key in sorted(stats):
            arms = stats[key]
            safe = {}
            for arm, a in arms.items():
                ok = not a["stopped"] and a["walls"] and a["low_pct"] is not None and a["low_pct"] >= 25 and (a["swap_growth"] or 0) < 1024
                if ok:
                    safe[arm] = statistics.median(a["walls"])
            line = f"- {key[0]}, {key[1]} builds: safe arms {', '.join(d_arm_order(safe)) or 'none'}"
            caps = [a for a in d_arm_order(safe) if a != "plain"]
            if safe and caps:
                best = min(safe.values())
                within = [a for a in caps if safe[a] <= best * 1.10]
                if within:
                    a = arms[within[0]]
                    line += f"; lowest safe median wall {fmt(best, 1)} s; the smallest capacity within 10 percent of it is {within[0][3:]}, median wall {fmt(safe[within[0]], 1)} s, lowest free {fmt(a['low_free'], 0)} MB, lowest memory_pressure free {fmt(a['low_pct'], 0)} percent. `[slots.heavy] capacity = {within[0][3:]}`."
                else:
                    line += f"; lowest safe median wall {fmt(best, 1)} s; no measured capacity is within 10 percent of it."
            summary.append(line)
        summary.append("")


def chart_e(summary):
    rows = read("E-verdicts.csv")
    meta = read("E.csv")
    if not rows:
        return
    groups = ["merged", "held", "dirty_tracked", "dirty_untracked", "unmerged", "held_differs"]
    names = {
        "merged": "Merged into main",
        "held": "Only untracked files main holds",
        "dirty_tracked": "Tracked edit, not committed",
        "dirty_untracked": "New untracked file",
        "unmerged": "Commit main does not hold",
        "held_differs": "Untracked file, bytes differ from main",
    }
    summary.append("## Scenario E, cleanup verdicts\n")
    summary.append("| Group | Workspaces | Expected | Verdicts seen | Removed | Kept work intact | Matches |")
    summary.append("|---|---|---|---|---|---|---|")
    table = []
    for g in groups:
        rs = [r for r in rows if r["group"] == g]
        if not rs:
            continue
        seen = sorted({r["verdict"] for r in rs})
        removed = sum(1 for r in rs if r["dir_gone"] == "yes")
        intact = [r for r in rs if r["kept_work_intact"] != "n/a"]
        ok = sum(1 for r in rs if r["match"] == "yes")
        it = f"{sum(1 for r in intact if r['kept_work_intact'] == 'yes')} of {len(intact)}" if intact else "n/a"
        summary.append(f"| {g} | {len(rs)} | {rs[0]['expected']} | {', '.join(seen)} | {removed} | {it} | {ok} of {len(rs)} |")
        table.append((names[g], rs[0]["expected"], ", ".join(seen), f"{removed} of {len(rs)}", it, f"{ok} of {len(rs)}", ok == len(rs)))
    gc_times = {}
    for r in meta:
        gc_times.setdefault(r["step"], []).append(fnum(r["seconds"]))
    for step, vals in sorted(gc_times.items()):
        med, lo, hi = spread(vals)
        summary.append(f"\n`wk gc` {'--apply' if step == 'apply' else '(dry run)'}: median {fmt(med, 2)} s over {len(vals)} runs, lowest {fmt(lo, 2)}, highest {fmt(hi, 2)}.")
    summary.append("")
    cols = [("Workspace state", 20), ("Expected", 300), ("Verdict seen", 390), ("Removed", 500), ("Work kept", 580), ("Right", 670)]
    top, rh = 80, 30
    svg = Svg(740, top + rh * (len(table) + 1) + 50)
    svg.text(20, 28, "Scenario E: what wk gc --apply removed", 16, weight="bold")
    svg.text(20, 48, f"{len(rows)} workspaces over {len({r['rep'] for r in rows})} repetitions, gc.quiet_minutes = 1 in the bench config.", 11, MUTED)
    for name, x in cols:
        svg.text(x, top, name, 12, MUTED, weight="bold")
    svg.line(16, top + 8, 724, top + 8, BORDER)
    for i, (name, exp, seen, rem, it, ok, good) in enumerate(table):
        y = top + rh * (i + 1)
        if i % 2 == 0:
            svg.rect(16, y - 19, 708, rh, "#f6f8fa")
        for (h, x), v in zip(cols, (name, exp, seen, rem, it, ok)):
            svg.text(x, y, v, 12, INK if (h != "Right" or good) else "#cf222e", weight="bold" if h == "Right" else "normal")
    svg.text(20, svg.h - 14, caption(meta), 10, MUTED)
    return svg.write("E-gc-verdicts.svg", "Scenario E: gc verdicts")


def summary_f(summary):
    rows = read("F.csv")
    if not rows:
        return
    stops = sum(int(r["gate_stops"]) for r in rows)
    pairs = sum(int(r["pairs_within_60s_other_folder"]) for r in rows)
    near = sum(int(r["stops_with_such_a_neighbor"]) for r in rows)
    summary.append("## Scenario F, Stop gates that end close together\n")
    summary.append(f"{stops} Stop-hook gates with a `ran=` folder in the copied log, {rows[0]['day_utc']} to {rows[-1]['day_utc']} (UTC days). {pairs} pairs from different folders ended within 60 s of each other; {near} gates were in such a pair.\n")
    summary.append("| Day (UTC) | Gates | Folders | Pairs within 60 s | Gates in a pair |")
    summary.append("|---|---|---|---|---|")
    for r in rows:
        summary.append(f"| {r['day_utc']} | {r['gate_stops']} | {r['folders']} | {r['pairs_within_60s_other_folder']} | {r['stops_with_such_a_neighbor']} |")
    summary.append("")


def summary_conditions(summary):
    summary.append("## Run conditions\n")
    summary.append("| Scenario | Rows | Start stamps | load1 at start, lowest | highest | Memory free %, lowest | Rows marked load_high | Rows marked stopped |")
    summary.append("|---|---|---|---|---|---|---|---|")
    for sc in ("A", "A-cache", "A-pool", "B", "C", "C-parallel", "D", "D-capacity", "E", "G", "G-queue"):
        rows = read(f"{sc}.csv")
        if not rows:
            continue
        starts = {r["started_at"] for r in rows}
        loads = readings(rows, "load1")
        mems = readings(rows, "mem_free_pct")
        load_cells = f"{fmt(min(loads), 2)} | {fmt(max(loads), 2)}" if loads else " | "
        mem_cell = fmt(min(mems), 0) if mems else ""
        hi = sum(1 for r in rows if "load_high" in r["flag"])
        st = sum(1 for r in rows if "stopped" in r["flag"])
        summary.append(f"| {sc} | {len(rows)} | {len(starts)} | {load_cells} | {mem_cell} | {hi} | {st} |")
    summary.append("")


# Row 47, the gate cache. METHOD.md, "Scenario G", fixed the reading rule and the chart design
# before the first timed run. Each chart below follows it; the titles are its templates.
G_STEPS = ("cold", "repeat", "edit", "revert")
G_STEP_COLORS = {"cold": "#0969da", "repeat": "#1a7f37", "edit": "#8250df", "revert": "#9a6700", "overhead": "#cf222e"}
G_STEP_NAMES = {
    "cold": "1 first run",
    "repeat": "2 run again, no change",
    "edit": "3 edit one file, run",
    "revert": "4 undo the edit, run",
    "overhead": "cache cost on a miss",
}
G_ARM_NAMES = {"cache_off": "Without the cache (WK_RUN_NO_CACHE=1)", "cache_on": "With the cache"}
G_ARMS = ("cache_off", "cache_on")
G_WAIT = "#afb8c1"
README_LINES = []


def g_dur(sec):
    """A total in the largest unit that keeps it over 1: hours, minutes or seconds."""
    if sec >= 3600:
        return f"{fmt(sec / 3600)} h"
    if sec >= 60:
        return f"{fmt(sec / 60)} min"
    return f"{fmt(sec)} s"


def plural(n, word, many=None):
    return f"{n} {word if n == 1 else (many or word + 's')}"


def g_one_machine(rows, summary, name):
    """The rows of the first machine in the CSV. Two machines never share one chart."""
    if not rows:
        return rows
    first = rows[0]["machine"]
    keep = [r for r in rows if r["machine"] == first]
    if len(keep) != len(rows):
        summary.append(f"`{name}` holds more than one machine. Only {first} is drawn; give each machine its own BENCH_DATA.\n")
    return keep


def g_rounds(rows):
    """Rounds the claims use: round 2 onward when there are two or more, else all."""
    rounds = sorted({int(r["run"]) for r in rows})
    return [n for n in rounds if n > 1] if len(rounds) > 1 else rounds


def g_wk_time(r):
    """wk's own time in one gate run: the wall minus the run time and the wait it logged."""
    return fnum(r["seconds"]) - (fnum(r["log_run_s"]) or 0) - (fnum(r["log_wait_s"]) or 0)


def g_label(x, y, s, color, svg, levels, size=10):
    """A value under its mark, in one row that slides right past the last label, with a leader
    line from the mark to it. levels holds the right edge of the last label."""
    w = len(s) * size * 0.56
    cx = max(x, (levels[0] + 8 + w / 2) if levels else x)
    levels[:] = [cx + w / 2]
    ty = y + 22
    svg.line(x, y + 1, cx, ty - 10, color)
    svg.text(cx, ty, s, size, color, "middle")


def g_session_stats(rows):
    use = g_rounds(rows)
    rows = [r for r in rows if r["step"] in G_STEPS and int(r["run"]) in use]
    per = {}  # (arm, run, step) -> [wall sum, wk time sum, hits, runs, failures]
    for r in rows:
        p = per.setdefault((r["way"], int(r["run"]), r["step"]), [0.0, 0.0, 0, 0, 0])
        p[0] += fnum(r["seconds"])
        p[1] += g_wk_time(r)
        p[2] += r["cached"] == "1"
        p[3] += 1
        p[4] += r["exit"] != "0"
    med = {(a, s): statistics.median(v[0] for (a2, _, s2), v in per.items() if a2 == a and s2 == s) for a in G_ARMS for s in G_STEPS if any(k[0] == a and k[2] == s for k in per)}
    over = {}
    for s in ("cold", "edit"):
        diffs = [per[("cache_on", n, s)][1] - per[("cache_off", n, s)][1] for n in use if ("cache_on", n, s) in per and ("cache_off", n, s) in per]
        if diffs:
            over[s] = statistics.median(diffs)
    totals = {}
    for a in G_ARMS:
        for n in use:
            t = [per[(a, n, s)][0] for s in G_STEPS if (a, n, s) in per]
            if len(t) == len(G_STEPS):
                totals.setdefault(a, {})[n] = sum(t)
    return use, rows, per, med, over, totals


def chart_g_session(summary):
    rows = read("G.csv")
    if not rows:
        return
    rows = g_one_machine(rows, summary, "G.csv")
    use, used, per, med, over, totals = g_session_stats(rows)
    if not all((a, s) in med for a in G_ARMS for s in G_STEPS):
        return
    gates = sorted({r["gate"] for r in used})
    tot = {a: sum(med[(a, s)] for s in G_STEPS) for a in G_ARMS}
    pairs = [(totals["cache_off"][n], totals["cache_on"][n]) for n in use if n in totals.get("cache_off", {}) and n in totals.get("cache_on", {})]
    saved = [a - b for a, b in pairs]
    wins = sum(1 for d in saved if d > 0)
    losses = sum(1 for d in saved if d < 0)
    hit_rows = [r for r in used if r["way"] == "cache_on" and r["step"] in ("repeat", "revert")]
    hits = sum(1 for r in hit_rows if r["cached"] == "1")
    miss_rows = [r for r in used if r["way"] == "cache_on" and r["step"] in ("cold", "edit")]
    stray = sum(1 for r in miss_rows if r["cached"] == "1")
    fails = sum(1 for r in used if r["exit"] != "0")
    summary.append("## Scenario G, one agent's session with and without the gate cache (row 47)\n")
    summary.append(f"Gates in each step: {', '.join(f'`{g}`' for g in gates)}. Rounds used: {', '.join(map(str, use))}. Each value is the median over those rounds of the step's wall time, all its gates together. wk's own time is the wall minus the run and wait that `runs.log` gives.\n")
    summary.append("| Step | Without the cache, s | With the cache, s | Hits with the cache | Non-zero exits |")
    summary.append("|---|---|---|---|---|")
    for s in G_STEPS:
        h = sum(per[k][2] for k in per if k[0] == "cache_on" and k[2] == s)
        n = sum(per[k][3] for k in per if k[0] == "cache_on" and k[2] == s)
        f = sum(per[k][4] for k in per if k[2] == s)
        summary.append(f"| {G_STEP_NAMES[s]} | {fmt(med[('cache_off', s)], 2)} | {fmt(med[('cache_on', s)], 2)} | {h} of {n} | {f} |")
    summary.append(f"| Whole session, sum of the step medians | {fmt(tot['cache_off'], 2)} | {fmt(tot['cache_on'], 2)} | | {fails} |")
    summary.append("")
    if saved:
        m, lo, hi = spread(saved)
        summary.append(f"Paired by round, the session took {fmt(m, 2)} s less with the cache (median; lowest {fmt(lo, 2)}, highest {fmt(hi, 2)}). The cache arm was faster in {wins} of {len(saved)} rounds (one-sided sign test p {fmt(sign_p(wins, len(saved)), 3)}) and slower in {losses} (p {fmt(sign_p(losses, len(saved)), 3)}).\n")
    for s, v in over.items():
        summary.append(f"Cache cost on a miss, step {G_STEP_NAMES[s]}: {fmt(v, 2)} s, the median over rounds of wk's own time with the cache minus without it.\n")
    summary.append(f"Steps 2 and 4 with the cache: {hits} hits of {len(hit_rows)} runs. Steps 1 and 3 with the cache: {stray} hits of {len(miss_rows)} runs, where none should be.\n")
    # The picture.
    W, left, pw = 900, 170, 590
    bh, ytop, gap = 36, 112, 48
    bar_y = {"cache_off": ytop, "cache_on": ytop + bh + gap}
    axis_y = bar_y["cache_on"] + bh + 52
    svg = Svg(W, axis_y + 80)
    off, on = tot["cache_off"], tot["cache_on"]
    title = f"One agent's gates, four steps: {fmt(off)} s without the cache, {fmt(on)} s with it"
    svg.text(20, 30, title, 17, weight="bold")
    svg.text(20, 50, f"Median of {plural(len(use), 'round')} per step. Each step runs {len(gates)} gate{'s' if len(gates) != 1 else ''}: {'; '.join(gates)}. One new workspace per arm and round.", 11, MUTED)
    lx = 20
    for k in G_STEPS + ("overhead",):
        svg.rect(lx, 66, 11, 11, G_STEP_COLORS[k])
        svg.text(lx + 15, 76, G_STEP_NAMES[k], 11)
        lx += 15 + len(G_STEP_NAMES[k]) * 6.2 + 16
    vmax, tick = nice_max(max(off, on))
    x_of = lambda v: left + v / vmax * pw
    t = 0
    while t <= vmax + 1e-9:
        svg.line(x_of(t), ytop - 10, x_of(t), axis_y, GRID)
        svg.text(x_of(t), axis_y + 14, fmt(t, 0 if tick >= 1 else 1), 10, MUTED, "middle")
        t += tick
    svg.line(left, axis_y, left + pw, axis_y, BORDER)
    svg.text(left + pw / 2, axis_y + 30, "seconds for the whole session; the axis starts at 0", 10, MUTED, "middle")
    for a in G_ARMS:
        y = bar_y[a]
        name, _, note = G_ARM_NAMES[a].partition(" (")
        svg.text(left - 10, y + bh / 2 + (0 if note else 4), name, 12, INK, "end", "bold")
        if note:
            svg.text(left - 10, y + bh / 2 + 14, note.rstrip(")"), 10, MUTED, "end")
        segs = []
        for s in G_STEPS:
            v = med[(a, s)]
            if a == "cache_on" and s in over:
                o = max(over[s], 0)
                segs.append((s, max(v - o, 0), v))
                segs.append(("overhead", o, over[s]))
            else:
                segs.append((s, v, v))
        x, levels = left, []
        for k, width_v, shown in segs:
            w = width_v / vmax * pw
            svg.rect(x, y, w, bh, G_STEP_COLORS[k])
            label = f"{fmt(shown)} s"
            if w >= len(label) * 6.2 + 8:
                svg.text(x + w / 2, y + bh / 2 + 4, label, 11, "#ffffff", "middle", "bold")
            else:
                name = "cost" if k == "overhead" else ("hit" if a == "cache_on" and k in ("repeat", "revert") else k)
                g_label(x + w / 2, y + bh, f"{name} {label}", G_STEP_COLORS[k], svg, levels)
            x += w
        svg.text(x + 8, y + bh / 2 + 5, f"{fmt(tot[a])} s", 13, INK, "start", "bold")
        if a == "cache_on":
            d = off - on
            svg.text(x + 8, y + bh / 2 + 21, f"{fmt(abs(d))} s {'less' if d >= 0 else 'more'}", 12, "#1a7f37" if d >= 0 else "#cf222e", "start", "bold")
    svg.text(20, svg.h - 30, "Steps 2 and 4 are hits when the tree is the one that passed before. Steps 1 and 3 run in full and pay the cache's tree hash.", 10, MUTED)
    svg.text(20, svg.h - 14, machine_caption(used, f" {used[0]['machine']}, check capacity {used[0]['check_capacity']}."), 10, MUTED)
    README_LINES.append(f"One agent's session of four gate steps took {fmt(off)} s without the cache and {fmt(on)} s with it (median of {plural(len(use), 'round')}). A first run cost {fmt(over.get('cold', 0), 2)} s more with the cache, for its tree hash and store.\n\n![{title}](docs/bench/G-session.svg)\n")
    return svg.write("G-session.svg", title)


def g_queue_walls(rows, arm):
    walls = {int(r["run"]): fnum(r["seconds"]) for r in rows if r["way"] == arm and r["step"] == "wall"}
    return {n: wall for n, wall in walls.items() if wall is not None}


def g_median_common_round(walls):
    """The round with the lower median cache_off wall, of the rounds with a wall in both arms."""
    off = walls["cache_off"]
    common = sorted(off.keys() & walls["cache_on"].keys(), key=lambda n: (off[n], n))
    return common[(len(common) - 1) // 2] if common else None


def chart_g_queue(summary):
    rows = read("G-queue.csv")
    if not rows:
        return
    rows = g_one_machine(rows, summary, "G-queue.csv")
    use = g_rounds(rows)
    ns = sorted({int(r["agents"]) for r in rows})
    cap = rows[0]["check_capacity"]
    summary.append("## Scenario G-queue, several agents through the check slot (row 47)\n")
    summary.append(f"Check capacity {cap}. Rounds used: {', '.join(map(str, use))}. Wall: from the common start to the last gate done. Summed wait: the sum over every gate run of the wait that `runs.log` gives. A hit never waits, so all of it is the wait of the runs that missed.\n")
    summary.append("| Agents | Arm | Rounds | Wall, median s | Min s | Max s | Summed wait, median s | Hits | Non-zero exits |")
    summary.append("|---|---|---|---|---|---|---|---|---|")
    panels = []
    for n in ns:
        rs = [r for r in rows if int(r["agents"]) == n and int(r["run"]) in use]
        walls = {a: g_queue_walls(rs, a) for a in G_ARMS}
        for a in G_ARMS:
            if not walls[a]:
                continue
            gr = [r for r in rs if r["way"] == a and r["step"] != "wall"]
            waits = [sum(fnum(r["log_wait_s"]) or 0 for r in gr if int(r["run"]) == k) for k in walls[a]]
            m, lo, hi = spread(list(walls[a].values()))
            summary.append(f"| {n} | {a} | {len(walls[a])} | {fmt(m, 2)} | {fmt(lo, 2)} | {fmt(hi, 2)} | {fmt(statistics.median(waits), 2)} | {sum(1 for r in gr if r['cached'] == '1')} | {sum(1 for r in gr if r['exit'] != '0')} |")
        pick = g_median_common_round(walls)
        if pick is None:
            continue
        panels.append((n, pick, {a: walls[a][pick] for a in G_ARMS}, [r for r in rs if int(r["run"]) == pick and r["step"] != "wall"]))
    summary.append("")
    if not panels:
        return
    W, left, pw, rh = 900, 150, 650, 17
    height = 96
    for n, *_ in panels:
        height += 34 + 2 * (24 + n * rh) + 10
    svg = Svg(W, height + 70)
    n, pick, pw_walls, _ = panels[-1]
    title = f"{n} agents through {plural(int(cap), 'check place')}: all gates done at {fmt(pw_walls['cache_off'])} s without the cache, {fmt(pw_walls['cache_on'])} s with it"
    svg.text(20, 30, title, 16, weight="bold")
    svg.text(20, 50, f"Each agent runs the same four steps in its own workspace, all starting together. One round per panel: the one with the median wall without the cache.", 11, MUTED)
    lx = 20
    for k in G_STEPS:
        svg.rect(lx, 64, 11, 11, G_STEP_COLORS[k])
        svg.text(lx + 15, 74, G_STEP_NAMES[k], 11)
        lx += 15 + len(G_STEP_NAMES[k]) * 6.2 + 14
    svg.add(f'<rect x="{lx:.1f}" y="67" width="18" height="6" fill="none" stroke="{MUTED}" stroke-width="1" stroke-dasharray="2 2"/>')
    svg.text(lx + 22, 74, "waits for a place", 11)
    lx += 22 + 100 + 14
    svg.add(f'<path d="M{lx + 5:.1f} 64 L{lx + 10:.1f} 70 L{lx + 5:.1f} 76 L{lx:.1f} 70 Z" fill="{INK}"/>')
    svg.text(lx + 14, 74, "cache hit", 11)
    vmax, tick = nice_max(max(max(p[2].values()) for p in panels))
    x_of = lambda v: left + v / vmax * pw
    y = 96
    for n, pick, walls, rs in panels:
        y += 22
        svg.text(20, y, f"{n} agents, round {pick}", 13, INK, weight="bold")
        y += 12
        for a in G_ARMS:
            ar = [r for r in rs if r["way"] == a]
            wsum = sum(fnum(r["log_wait_s"]) or 0 for r in ar)
            svg.text(20, y + 14, G_ARM_NAMES[a].split(" (")[0], 12, INK, weight="bold")
            svg.text(left, y + 14, f"all done at {fmt(walls[a])} s; waits for a place {fmt(wsum)} s in all", 11, INK, weight="bold")
            y += 20
            t = 0
            while t <= vmax + 1e-9:
                svg.line(x_of(t), y, x_of(t), y + n * rh, GRID)
                t += tick
            for k in range(1, n + 1):
                yy = y + (k - 1) * rh
                svg.text(left - 8, yy + 12, f"agent {k}", 10, MUTED, "end")
                end = 0
                for r in sorted((r for r in ar if r["agent"] == str(k)), key=lambda r: fnum(r["start_offset_s"])):
                    s0, sec = fnum(r["start_offset_s"]), fnum(r["seconds"])
                    wt, rt = fnum(r["log_wait_s"]) or 0, fnum(r["log_run_s"]) or 0
                    end = max(end, s0 + sec)
                    if r["cached"] == "1":
                        cx = x_of(s0 + sec / 2)
                        svg.add(f'<path d="M{cx:.1f} {yy + 3:.1f} L{cx + 5:.1f} {yy + 8.5:.1f} L{cx:.1f} {yy + 14:.1f} L{cx - 5:.1f} {yy + 8.5:.1f} Z" fill="{INK}"/>')
                        continue
                    if wt > 0:
                        svg.add(f'<rect x="{x_of(s0):.1f}" y="{yy + 6:.1f}" width="{wt / vmax * pw:.1f}" height="5" fill="none" stroke="{MUTED}" stroke-width="1" stroke-dasharray="2 2"/>')
                    xr = x_of(s0 + sec - rt)
                    wr = rt / vmax * pw
                    svg.rect(xr, yy + 2, wr, rh - 4, G_STEP_COLORS[r["step"]])
                    if wr >= 26:
                        svg.text(xr + wr / 2, yy + 12, fmt(rt), 9, "#ffffff", "middle", "bold")
                svg.text(x_of(end) + 9, yy + 12, f"{fmt(end)} s", 9, MUTED)
            y += n * rh + 4
        t = 0
        while t <= vmax + 1e-9:
            svg.text(x_of(t), y + 10, fmt(t, 0 if tick >= 1 else 1), 10, MUTED, "middle")
            t += tick
        svg.line(left, y, left + pw, y, BORDER)
        y += 14
    svg.text(left + pw / 2, y + 12, "seconds from the common start; the axis starts at 0 and is the same for every row", 10, MUTED, "middle")
    svg.text(20, svg.h - 14, machine_caption(rows, f" {rows[0]['machine']}, check capacity {cap}."), 10, MUTED)
    README_LINES.append(f"With {n} agents and {plural(int(cap), 'check place')}, every gate was done at {fmt(pw_walls['cache_off'])} s without the cache and {fmt(pw_walls['cache_on'])} s with it (round {pick}, the median round).\n\n![{title}](docs/bench/G-queue.svg)\n")
    return svg.write("G-queue.svg", title)


def chart_g_real(summary):
    rows = read("G-real.csv")
    if not rows:
        return
    rows = g_one_machine(rows, summary, "G-real.csv")
    repo, machine = rows[0]["repo"], rows[0]["machine"]
    first, last = rows[0]["day"], rows[-1]["day"]
    run_s = sum(fnum(r["run_s"]) for r in rows)
    rep_s = sum(fnum(r["repeat_s"]) for r in rows)
    runs = sum(int(r["runs"]) for r in rows)
    reps = sum(int(r["repeat_runs"]) for r in rows)
    on = [r for r in rows if r["day"] >= "2026-12-07"]
    hits = sum(int(r["hits"]) for r in on)
    hit_s = sum(fnum(r["hit_saved_s"]) for r in on)
    base = [r for r in rows if "2026-11-11" <= r["day"] <= "2026-12-06"]
    summary.append("## Scenario G-real, what real use repeated (row 47)\n")
    summary.append(f"Read from a copy of `runs.log` on {machine}, {rows[0]['read_at']}. Runs of the cached check spellings in `{repo}`, {first} to {last}: {plural(runs, 'run')}, {fmt(run_s / 3600, 2)} h of run time. Passes that repeated a pass of the same command in the same directory within 10 minutes: {plural(reps, 'run')}, {fmt(rep_s / 3600, 2)} h. That is an upper limit on what the cache could skip, not a saving: a repeat on a changed tree is a miss.\n")
    if base:
        summary.append(f"The README baseline counts every run of every repository from 2026-11-11 to 2026-12-06: 963 of 4,793 runs, 1.95 h. The same count from this copy: {sum(int(r['all_repeat_runs']) for r in base)} of {sum(int(r['all_runs']) for r in base)} runs, {fmt(sum(fnum(r['all_repeat_s']) for r in base) / 3600, 2)} h.\n")
    summary.append(f"Real cache hits in `{repo}` from 2026-12-07: {hits}, {fmt(hit_s, 1)} s saved. Too few to read.\n")
    summary.append("| Day | Runs | Run time, min | Repeats | Repeat time, min | Hits |")
    summary.append("|---|---|---|---|---|---|")
    for r in rows:
        summary.append(f"| {r['day']} | {r['runs']} | {fmt(fnum(r['run_s']) / 60)} | {r['repeat_runs']} | {fmt(fnum(r['repeat_s']) / 60)} | {r['hits']} |")
    summary.append("")
    ran_c, rep_c = "#0969da", "#bc4c00"
    W, left, top, ph = 900, 60, 130, 230
    pw = W - left - 30
    svg = Svg(W, top + ph + 110)
    title = f"{g_dur(rep_s)} of {g_dur(run_s)} of check gates repeated a pass in the same folder within 10 minutes"
    svg.text(20, 30, title, 16, weight="bold")
    svg.text(20, 50, f"An upper limit on what the cache could skip, not a saving: a repeat on a changed tree is a miss. {repo}, {first} to {last}.", 12, INK, weight="bold")
    svg.rect(20, 64, 11, 11, ran_c)
    svg.text(35, 74, "gate run time that day, minutes", 11)
    svg.rect(230, 64, 11, 11, rep_c)
    svg.text(245, 74, "of it, a pass that repeated a pass in the same folder within 10 minutes", 11)
    vmax, tick = nice_max(max(fnum(r["run_s"]) / 60 for r in rows) or 1)
    y_of = lambda v: top + ph - v / vmax * ph
    t = 0
    while t <= vmax + 1e-9:
        svg.line(left, y_of(t), left + pw, y_of(t), GRID)
        svg.text(left - 6, y_of(t) + 4, fmt(t, 0 if tick >= 1 else 1), 10, MUTED, "end")
        t += tick
    bw = pw / len(rows)
    nd = lambda v: fmt(v, 0) if v >= 10 else fmt(v, 1)
    for i, r in enumerate(rows):
        x = left + i * bw
        tv, rv = fnum(r["run_s"]) / 60, fnum(r["repeat_s"]) / 60
        svg.rect(x + bw * 0.15, y_of(tv), bw * 0.7, ph - (y_of(tv) - top), ran_c)
        svg.rect(x + bw * 0.15, y_of(rv), bw * 0.7, ph - (y_of(rv) - top), rep_c)
        svg.text(x + bw / 2, y_of(tv) - 4, nd(tv), 9, ran_c, "middle", "bold")
        svg.text(x + bw / 2, top + ph + 13, r["day"][5:], 8, MUTED, "middle")
        svg.text(x + bw / 2, top + ph + 26, nd(rv), 9, rep_c, "middle", "bold")
        if r["day"] == "2026-12-07":
            svg.line(x, top - 14, x, top + ph, INK, 1, "4 3")
            svg.text(x - 4, top - 4, f"cache on from 2026-12-07: {plural(hits, 'real hit')} since, {fmt(hit_s, 1)} s, too few to read", 10, INK, "end")
    svg.line(left, top + ph, left + pw, top + ph, BORDER)
    svg.text(left - 6, top + ph + 26, "repeat", 9, rep_c, "end")
    svg.text(left + pw / 2, top + ph + 44, "day; minutes of gate run time, the axis starts at 0", 10, MUTED, "middle")
    svg.text(20, svg.h - 30, "Counted: runs of the spellings with cache = true in the slots file, in folders of the repository. A cache hit ran nothing and is not counted as a run.", 10, MUTED)
    svg.text(20, svg.h - 14, f"Read {rows[0]['read_at'][:10]} from runs.log on {machine}. wk {rows[0]['wk_version']}.", 10, MUTED)
    README_LINES.append(f"In real use, {g_dur(rep_s)} of the {g_dur(run_s)} of {repo} check gates from {first} to {last} repeated a pass in the same folder within 10 minutes. That is the most the cache could have skipped, not what it saved.\n\n![{title}](docs/bench/G-real.svg)\n")
    return svg.write("G-real.svg", title)


def summary_g_readme(summary):
    if not README_LINES:
        return
    summary.append("## README text for the gate cache (row 47)\n")
    summary.append("Paste under \"Measured\" in the README once the owner's run is committed.\n")
    summary.append("```markdown")
    summary.extend(README_LINES)
    summary.append("```\n")


def main():
    summary = ["# Benchmark summary", "", "Generated by `docs/bench/chart.py` from `docs/bench/data/*.csv`. Do not edit by hand.", ""]
    made = []
    for fn in (chart_a, chart_a_cache, chart_a_pool, chart_b, chart_c, chart_c_parallel, chart_d, chart_d_capacity, chart_e, chart_g_session, chart_g_queue, chart_g_real):
        r = fn(summary)
        if r:
            made.append(r)
    recommend_row36(summary)
    summary_f(summary)
    summary_g_readme(summary)
    summary_conditions(summary)
    with open(os.path.join(OUT, "SUMMARY.md"), "w") as f:
        f.write("\n".join(summary) + "\n")
    for path, size in made:
        print(f"{os.path.basename(path)} {size} bytes", file=sys.stderr)
        if size > 50000:
            print(f"chart.py: {path} is over 50 KB", file=sys.stderr)
            sys.exit(1)


if __name__ == "__main__":
    main()
