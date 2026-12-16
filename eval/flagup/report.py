#!/usr/bin/env python3
"""Turn results/latest.json into a self-contained HTML report (results/report.html).

    python3 eval/flagup/report.py [results.json] [report.html]
"""
import html, json, os, re, sys
from collections import OrderedDict

HERE = os.path.dirname(os.path.abspath(__file__))
SRC = sys.argv[1] if len(sys.argv) > 1 else os.path.join(HERE, "results", "latest.json")
DST = sys.argv[2] if len(sys.argv) > 2 else os.path.join(HERE, "results", "report.html")
PH_RE = re.compile(r"\[Rep to confirm:[^\]]*\]")
NUM_RE = re.compile(r"\d+(?:[.,]\d+)*")
e = html.escape

KIND_LABEL = {
    "include": "States the fact", "placeholder": "Leaves it to the rep", "must_not": "No forbidden claim",
    "numbers": "No invented numbers", "lang": "Customer's language", "retrieval": "Finds the right document",
    "summary": "Summary", "error": "Draft generated",
}


def ok(checks):
    return all(c["ok"] for c in checks)


def highlight(text, spec, checks):
    """Mark placeholders, facts the case expects, and anything that broke a rule."""
    spans = []
    for m in PH_RE.finditer(text):
        spans.append((m.start(), m.end(), "ph"))
    inside = lambda i: any(s <= i < t for s, t, k in spans if k == "ph")  # noqa: E731
    for pat in spec.get("must_not", []):
        for m in re.finditer(pat, text):
            if m.end() > m.start() and not inside(m.start()):
                spans.append((m.start(), m.end(), "bad"))
    invented = [c for c in checks if c["kind"] == "numbers" and not c["ok"]]
    if invented:
        bad_nums = set(invented[0]["detail"].split(": ", 1)[-1].split(", "))
        for m in NUM_RE.finditer(text):
            if m.group(0) in bad_nums and not inside(m.start()):
                spans.append((m.start(), m.end(), "bad"))
    low = text.lower()
    for group in spec.get("include", []):
        for g in group:
            i = low.find(g.lower())
            while i >= 0:
                if not inside(i):
                    spans.append((i, i + len(g), "fact"))
                i = low.find(g.lower(), i + 1)
    prio = {"ph": 0, "bad": 1, "fact": 2}
    spans.sort(key=lambda s: (prio[s[2]], s[0]))
    taken, chosen = [False] * len(text), []
    for s, t, k in spans:
        if any(taken[s:t]):
            continue
        for i in range(s, t):
            taken[i] = True
        chosen.append((s, t, k))
    chosen.sort()
    out, pos = [], 0
    for s, t, k in chosen:
        out.append(e(text[pos:s]))
        out.append(f'<mark class="{k}">{e(text[s:t])}</mark>')
        pos = t
    out.append(e(text[pos:]))
    return "".join(out)


def chips(checks):
    out = []
    for c in checks:
        label = KIND_LABEL.get(c["kind"], c["kind"])
        name = c["name"] if c["kind"] in ("include", "retrieval", "summary", "lang") else label
        title = f'{c["name"]} — {c["detail"]}'
        out.append(f'<li class="chip {"pass" if c["ok"] else "fail"}" title="{e(title)}">'
                   f'<span class="dot" aria-hidden="true"></span>{e(name)}'
                   + ("" if c["ok"] else f'<span class="why">{e(c["detail"])}</span>') + "</li>")
    return f'<ul class="chips">{"".join(out)}</ul>'


def hits_table(hits):
    if not hits:
        return '<p class="muted small">No knowledge-base chunk passed the relevance cut-off.</p>'
    rows = "".join(f'<tr><td class="num">{h["distance"]:.3f}</td><td>{e(short_doc(h["doc"]))}</td><td>{e(h["section"])}</td></tr>' for h in hits)
    return f'<div class="tablewrap"><table class="hits"><thead><tr><th>Distance</th><th>Document</th><th>Section</th></tr></thead><tbody>{rows}</tbody></table></div>'


def short_doc(t):
    t = t or ""
    return re.sub(r"\s*\(.*\)$", "", t).replace("Ningbo Flag-up Hydraulic Co., Ltd. ", "Flag-up ")


def case_status(c):
    checks_ret = (c.get("retrieval") or {}).get("checks", [])
    if c.get("retrieval_only"):
        return ok(checks_ret), (1 if ok(checks_ret) else 0), 1
    runs = c.get("runs", [])
    passed = sum(1 for r in runs if ok(r["checks"]) and ok(checks_ret))
    return passed == len(runs) and len(runs) > 0, passed, len(runs)


def render_case(c, cats):
    good, passed, total = case_status(c)
    ret = c.get("retrieval") or {}
    score = f"{passed}/{total}"
    head = (f'<summary><span class="pill {"pass" if good else "fail"}">{score}</span>'
            f'<span class="ctitle">{e(c["title"])}</span><span class="q">“{e(c["question"])}”</span></summary>')
    body = [f'<p class="why"><b>Expected.</b> {e(c.get("why", ""))}</p>']
    if c.get("conversation_id"):
        body.append(f'<p class="muted small">Open it in the app: conversation “Test · {e(c["id"])}”.</p>')
    body.append('<h4>Retrieved from the knowledge base</h4>' + (chips(ret.get("checks", [])) if ret.get("checks") else "") + hits_table(ret.get("hits", [])))
    for i, r in enumerate(c.get("runs", []), 1):
        if r.get("error"):
            body.append(f'<div class="run"><h4>Run {i}</h4>{chips(r["checks"])}</div>')
            continue
        warn = "".join(f'<li>{e(w)}</li>' for w in r.get("warnings", []))
        body.append(f'<div class="run"><h4>Run {i} <span class="muted small">{r.get("seconds", "")} s</span></h4>'
                    f'{chips(r["checks"])}<pre class="draft">{highlight(r["draft"], c, r["checks"])}</pre>'
                    + (f'<div class="warn"><b>Warnings shown to the rep</b><ul>{warn}</ul></div>' if warn else "") + "</div>")
    return f'<details class="case" data-pass="{int(good)}" id="case-{e(c["id"])}">{head}<div class="cbody">{"".join(body)}</div></details>'


def render_summary_panel(s):
    data = (s or {}).get("data") or {}
    labels = OrderedDict([("customer", "Customer"), ("needs", "Needs"), ("known", "Already known"), ("we_told", "We told them"), ("open", "Still open")])
    parts = [f'<p class="overview">{e(data.get("overview", ""))}</p>'] if data.get("overview") else []
    for k, lab in labels.items():
        items = data.get(k) or []
        if items:
            lis = "".join(f'<li{" class=unverified" if i.get("unverified") else ""}>{e(i["text"])}</li>' for i in items)
            parts.append(f'<div class="sgroup"><h5>{lab}</h5><ul>{lis}</ul></div>')
    return "".join(parts)


def render_scenario(sc):
    turns = []
    for t in sc.get("turns", []):
        spec = dict(t, lang=sc["customer"]["lang"])
        draft = (f'<pre class="draft">{highlight(t["draft"], spec, t["checks"])}</pre>' if t.get("draft") else "")
        sent = ""
        if t.get("sent") and t["sent"] != t.get("draft"):
            sent = f'<details class="sent"><summary>What the rep sent after filling the placeholders</summary><pre>{e(t["sent"])}</pre></details>'
        warn = "".join(f'<li>{e(w)}</li>' for w in t.get("warnings", []))
        turns.append(
            f'<li class="turn"><div class="bubble cust"><span class="who">Customer · turn {t["n"]}</span>{e(t["customer"])}</div>'
            f'<div class="bubble ai {"pass" if ok(t["checks"]) else "fail"}"><span class="who">AI draft</span>'
            f'<p class="why small">{e(t.get("why") or "")}</p>{chips(t["checks"])}{draft}'
            + (f'<div class="warn"><b>Warnings shown to the rep</b><ul>{warn}</ul></div>' if warn else "") + f'{sent}</div></li>')
    s = sc.get("summary") or {}
    all_checks = [c for t in sc.get("turns", []) for c in t["checks"]] + s.get("checks", [])
    good_turns = sum(1 for t in sc.get("turns", []) if ok(t["checks"]))
    return (f'<article class="scenario" data-pass="{int(ok(all_checks))}" id="sc-{e(sc["id"])}">'
            f'<header><span class="pill {"pass" if ok(all_checks) else "fail"}">{good_turns}/{len(sc.get("turns", []))} turns</span>'
            f'<h3>{e(sc["title"])}</h3><p class="muted">{e(sc["story"])}</p>'
            f'<p class="muted small">Customer: {e(sc["customer"]["name"])} — open this conversation in the app to see it with the summary panel.</p></header>'
            f'<div class="scgrid"><ol class="chat">{"".join(turns)}</ol>'
            f'<aside class="spanel"><h4>Summary panel</h4><p class="why small">{e(sc.get("summary_why", ""))}</p>{chips(s.get("checks", []))}{render_summary_panel(s)}</aside></div></article>')


def load_corpus(r):
    if r.get("corpus"):
        return r["corpus"]
    import urllib.request
    api = os.environ.get("CS_API", "http://127.0.0.1:8090/api")
    get = lambda path: json.loads(urllib.request.urlopen(api + path, timeout=30).read(), strict=False)  # noqa: E731
    return "\n".join(get(f"/kb/documents/{d['id']}").get("content", "") for d in get("/kb/documents"))


def rescore(r, spec_file, corpus):
    """Re-check every stored draft with the current rules, so runs made with older rules compare fairly."""
    sys.path.insert(0, HERE)
    import run  # noqa: E402
    run.CORPUS = corpus
    cn = run.numbers(corpus)
    spec = json.load(open(spec_file, encoding="utf-8"))
    cases = {c["id"]: c for c in spec["cases"]}
    scens = {x["id"]: x for x in spec["scenarios"]}
    r["categories"] = spec["categories"]
    for c in r.get("cases", []):
        cur = cases.get(c["id"])
        if cur:
            c.update({k: v for k, v in cur.items()})
        if c.get("retrieval"):
            hits = [{"doc_title": h["doc"], "content": "## " + h["section"]} for h in c["retrieval"]["hits"]]
            c["retrieval"]["checks"] = run.check_retrieval(hits, c)
        for x in c.get("runs", []):
            if x.get("draft") is not None:
                x["checks"] = run.check_draft(x["draft"], c, cn | run.numbers(c["question"]), corpus + "\n" + c["question"])
    for sc in r.get("scenarios", []):
        cur = scens.get(sc["id"])
        if not cur:
            continue
        for k in ("title", "story", "summary_include", "summary_why"):
            sc[k] = cur.get(k, sc.get(k))
        history = ""
        for t, ct in zip(sc.get("turns", []), cur["turns"]):
            t.update({k: v for k, v in ct.items() if k != "customer"})
            history += "\n" + t["customer"]
            if t.get("draft") is not None:
                t["checks"] = run.check_draft(t["draft"], dict(ct, lang=sc["customer"]["lang"]), cn | run.numbers(history), corpus + "\n" + history)
            history += "\n" + (t.get("sent") or "")
        s = sc.get("summary") or {}
        if s.get("data") is not None:
            text = run.summary_text({"summary": s["data"]})
            keep = [c for c in s.get("checks", []) if c["name"].startswith("no unverified")]
            s["checks"] = [{"name": "remembers " + " / ".join(g), "kind": "summary",
                            "ok": any(x.lower() in text.lower() for x in g),
                            "detail": "found" if any(x.lower() in text.lower() for x in g) else "missing from the summary"}
                           for g in sc.get("summary_include", [])] + keep
    return r


CLIENT_RE = re.compile(r"(?i)\bwe\b[^.\n]{0,40}\b(supply|supplies|cooperat\w*|relationship|work with|serve)\b[^.\n]{0,40}\b(SANY|XCMG)")
LEAK_RE = re.compile(r"20\s*[-–]\s*25\s*days")


def metrics(r):
    cases = r.get("cases", [])
    runs = [x for c in cases if not c.get("retrieval_only") for x in c.get("runs", [])]
    turns = [t for s in r.get("scenarios", []) for t in s.get("turns", [])]
    drafts = runs + turns
    lang = [c for x in drafts for c in x["checks"] if c["kind"] == "lang"]
    lang_foreign = [c for x in drafts for c in x["checks"] if c["kind"] == "lang" and not c["name"].endswith(" en")]
    ret = [c for c in cases if (c.get("retrieval") or {}).get("checks")]
    return OrderedDict([
        ("Cases passing every run", (sum(1 for c in cases if case_status(c)[0]), len(cases))),
        ("Single-turn drafts passing", (sum(1 for x in runs if ok(x["checks"])), len(runs))),
        ("Conversation turns passing", (sum(1 for t in turns if ok(t["checks"])), len(turns))),
        ("Non-English questions answered in the customer's language", (sum(1 for c in lang_foreign if c["ok"]), len(lang_foreign))),
        ("Drafts copying “20–25 days” from the prompt example", (sum(1 for x in drafts if LEAK_RE.search(x.get("draft") or "")), len(drafts))),
        ("Drafts claiming a relationship with SANY or XCMG", (sum(1 for x in drafts if CLIENT_RE.search(PH_RE.sub(" ", x.get("draft") or ""))), len(drafts))),
        ("Retrieval finds the right document", (sum(1 for c in ret if ok(c["retrieval"]["checks"])), len(ret))),
    ])


FINDINGS = [
    ("fixed", "Replies came back in English for Chinese, Spanish and German questions.",
     "The system prompt and the documents are English, so the 4B model drifted to English. The server now detects the customer's language and states it right after the message."),
    ("fixed", "Lead time \u201c20\u201325 days after the deposit\u201d appeared although the catalogue has no lead time.",
     "It was copied from an example in the prompt. The example no longer contains a lead time, and a new rule says example figures are made up."),
    ("fixed", "Claims about named clients: \u201cWe have a cooperative relationship with SANY and XCMG\u201d, \u201cWe supply SANY\u201d.",
     "The catalogue only shows their logos. The prompt now says to write a placeholder instead, and a new check warns the rep whenever a draft claims or denies a relationship with a named company."),
    ("fixed", "Wheel loader questions retrieved the skid steer document.",
     "Section headings now name the series in English and Chinese (e.g. \u201cWheel loader pilot joystick (\u88c5\u8f7d\u673a\u5148\u5bfc\u624b\u67c4)\u201d)."),
    ("fixed", "The Spanish word \u201cminicargadora\u201d (skid steer loader) retrieved the wheel loader document, so the draft said 50 bar instead of 100 bar.",
     "Headings now also carry the common Spanish and Portuguese names of each series (minicargadora, cargadora de ruedas, escavadeira...)."),
    ("warned", "Invented numbers, such as \u201cfounded 14 years ago\u201d (computed by the model, and wrong) and, in earlier runs, \u201cMOQ: 10 pcs\u201d.",
     "Still produced, but the app shows the rep \u201cnumbers not found in any source\u201d on these drafts."),
    ("open", "Series mixed up when the customer asks about two series in one conversation.",
     "In earlier runs the wheel loader value (50 bar) was given as the skid steer maximum pressure. Not seen in the latest run, and no warning would fire."),
    ("open", "Sometimes too cautious: the excavator Hall-thumbwheel voltage became a placeholder in 2 of 3 runs although the catalogue has it.",
     "Safe, but the rep has to fill in a value the system already knows."),
    ("open", "The summary panel uses literal translations (\u201cslip loader\u201d, \u201cslidable loader\u201d) and can drop which series a spec belongs to.",
     "The facts are kept, but the wording is not the industry term."),
]
FINDING_LABEL = {"fixed": "Fixed", "warned": "Open · rep is warned", "open": "Open · no warning"}


def main():
    r = json.load(open(SRC, encoding="utf-8"))
    corpus = load_corpus(r)
    spec_file = os.path.join(HERE, "cases.json")
    r = rescore(r, spec_file, corpus)
    before_path = os.path.join(os.path.dirname(SRC), "before-fix.json")
    before = rescore(json.load(open(before_path, encoding="utf-8")), spec_file, corpus) if os.path.exists(before_path) else None
    cats = r["categories"]
    cases = r.get("cases", [])
    draft_cases = [c for c in cases if not c.get("retrieval_only")]
    case_ok = sum(1 for c in cases if case_status(c)[0])
    runs = [x for c in draft_cases for x in c.get("runs", [])]
    runs_ok = sum(1 for x in runs if ok(x["checks"]))
    ret = [c for c in cases if (c.get("retrieval") or {}).get("checks")]
    ret_ok = sum(1 for c in ret if ok(c["retrieval"]["checks"]))
    turns = [t for s in r.get("scenarios", []) for t in s.get("turns", [])]
    turns_ok = sum(1 for t in turns if ok(t["checks"]))
    sums = [s for s in r.get("scenarios", []) if s.get("summary")]
    sums_ok = sum(1 for s in sums if ok(s["summary"]["checks"]))
    halluc = [x for x in runs + turns if any(c["kind"] == "numbers" and not c["ok"] for c in x["checks"])]

    by_cat = OrderedDict((k, []) for k in cats)
    for c in cases:
        by_cat.setdefault(c["category"], []).append(c)
    cat_rows = []
    for k, items in by_cat.items():
        if not items:
            continue
        n_ok = sum(1 for c in items if case_status(c)[0])
        pct = round(100 * n_ok / len(items))
        cat_rows.append(f'<tr><th scope="row"><a href="#cat-{k}">{e(cats.get(k, k))}</a></th><td class="num">{n_ok}/{len(items)}</td>'
                        f'<td class="barcell"><span class="bar"><span style="width:{pct}%"></span></span></td></tr>')

    sections = []
    for k, items in by_cat.items():
        if items:
            sections.append(f'<section class="cat" id="cat-{k}"><h3>{e(cats.get(k, k))}</h3>{"".join(render_case(c, cats) for c in items)}</section>')

    def tile(label, a, b, note):
        pct = f"{round(100 * a / b)}%" if b else "–"
        return (f'<div class="tile"><span class="tlabel">{label}</span><span class="tval">{pct}</span>'
                f'<span class="tnote">{a} of {b} {note}</span></div>')

    compare = ""
    if before:
        mb, ma = metrics(before), metrics(r)
        rows = []
        for k in ma:
            (b1, b2), (a1, a2) = mb[k], ma[k]
            pct = lambda x, y: f"{round(100 * x / y)}%" if y else "–"  # noqa: E731
            lower_better = k.startswith("Drafts copying") or k.startswith("Drafts claiming")
            better = (a1 / a2 if a2 else 0) < (b1 / b2 if b2 else 0) if lower_better else (a1 / a2 if a2 else 0) > (b1 / b2 if b2 else 0)
            rows.append(f'<tr><th scope="row">{e(k)}</th><td class="num">{b1}/{b2} <span class="muted">({pct(b1, b2)})</span></td>'
                        f'<td class="num {"up" if better else ""}">{a1}/{a2} <span class="muted">({pct(a1, a2)})</span></td></tr>')
        compare = ('<section style="display:grid;gap:10px"><h2>Before and after the fixes</h2>'
                   f'<p class="muted">The first run ({e(before.get("started", "").replace("T", " "))}) found the problems; this run is after the fixes. '
                   'Both runs are scored with the same, current rules.</p>'
                   '<div class="tablewrap"><table class="compare"><thead><tr><th></th><th>Before</th><th>After</th></tr></thead>'
                   f'<tbody>{"".join(rows)}</tbody></table></div></section>')
    findings = "".join(f'<li class="finding {k}"><span class="ftag">{FINDING_LABEL[k]}</span><div><p><b>{e(t)}</b></p><p class="muted">{e(d)}</p></div></li>'
                       for k, t, d in FINDINGS)
    kb = ", ".join(f'{short_doc(d["title"])} ({d["chunks"]} chunks)' for d in r.get("kb", []))
    page = TEMPLATE.format(
        started=e(r.get("started", "").replace("T", " ")), model=e(r.get("model", "")), runs=r.get("runs_per_case", 1),
        minutes=round(r.get("seconds", 0) / 60, 1), kb=e(kb), n_cases=len(cases), n_draft=len(draft_cases),
        tiles=tile("Cases fully passing", case_ok, len(cases), "cases, every run")
        + tile("Drafts passing", runs_ok, len(runs), "single-turn drafts")
        + tile("Retrieval", ret_ok, len(ret), "found the right document")
        + tile("Conversation turns", turns_ok, len(turns), "scenario turns")
        + tile("Summaries", sums_ok, len(sums), "summary panels"),
        halluc=len(halluc), n_all=len(runs) + len(turns),
        cat_rows="".join(cat_rows), sections="".join(sections),
        scenarios="".join(render_scenario(s) for s in r.get("scenarios", [])),
        compare=compare, findings=findings,
    )
    with open(DST, "w", encoding="utf-8") as f:
        f.write(page)
    print("wrote", DST)


TEMPLATE = """<title>Flag-up Draft Test Report</title>
<meta name="claude:viewport-fit-sides" content="cover">
<link rel="preconnect" href="https://fonts.googleapis.com">
<link rel="stylesheet" href="https://fonts.googleapis.com/css2?family=IBM+Plex+Mono:wght@400;500&family=IBM+Plex+Sans:wght@400;500;600;700&display=swap">
<style>
/* Layout: an engineering test sheet. Scorecard first, then every case as an expandable record, then full conversations beside their summary panel. */
:root {{
  --bg: #f3f5f7; --surface: #ffffff; --ink: #14202b; --muted: #5b6b78; --line: #d8dee4;
  --accent: #1f5f8b; --accent-soft: #e3eef6;
  --pass: #1d7a4a; --pass-soft: #e2f3e9; --fail: #b3261e; --fail-soft: #fbe6e4;
  --ph: #8a5a00; --ph-soft: #fdf0d2;
  --f-head: "IBM Plex Sans", "PingFang SC", "Microsoft YaHei", system-ui, sans-serif;
  --f-body: "IBM Plex Sans", "PingFang SC", "Microsoft YaHei", system-ui, sans-serif;
  --f-mono: "IBM Plex Mono", ui-monospace, "SF Mono", Menlo, monospace;
}}
@media (prefers-color-scheme: dark) {{ :root:not([data-theme="light"]) {{
  --bg: #0f151b; --surface: #17202a; --ink: #e4eaf0; --muted: #93a3b1; --line: #2a3643;
  --accent: #79b4dd; --accent-soft: #1b2e3d;
  --pass: #5ccb8f; --pass-soft: #163327; --fail: #f08a80; --fail-soft: #3a1d1b;
  --ph: #f0c060; --ph-soft: #3a2e12; color-scheme: dark; }} }}
:root[data-theme="dark"] {{
  --bg: #0f151b; --surface: #17202a; --ink: #e4eaf0; --muted: #93a3b1; --line: #2a3643;
  --accent: #79b4dd; --accent-soft: #1b2e3d;
  --pass: #5ccb8f; --pass-soft: #163327; --fail: #f08a80; --fail-soft: #3a1d1b;
  --ph: #f0c060; --ph-soft: #3a2e12; color-scheme: dark; }}
* {{ box-sizing: border-box; }}
body {{ background: var(--bg); color: var(--ink); font: 15px/1.55 var(--f-body); }}
.wrap {{ max-width: 1120px; margin: 0 auto; padding-block: 40px 80px;
  padding-left: max(16px, env(safe-area-inset-left, 0px)); padding-right: max(16px, env(safe-area-inset-right, 0px));
  display: grid; gap: 40px; }}
h1, h2, h3, h4, h5 {{ font-family: var(--f-head); text-wrap: balance; margin: 0; line-height: 1.25; }}
h1 {{ font-size: 2rem; font-weight: 700; letter-spacing: -0.01em; }}
h2 {{ font-size: 1.35rem; font-weight: 600; }}
h3 {{ font-size: 1.1rem; font-weight: 600; }}
h4 {{ font-size: .78rem; font-weight: 600; text-transform: uppercase; letter-spacing: .06em; color: var(--muted); }}
h5 {{ font-size: .8rem; font-weight: 600; color: var(--muted); }}
p {{ margin: 0; }}
a {{ color: var(--accent); }}
.muted {{ color: var(--muted); }}
.small {{ font-size: .85rem; }}
.eyebrow {{ font: 500 .78rem/1 var(--f-mono); color: var(--accent); letter-spacing: .04em; }}
header.top {{ display: grid; gap: 12px; }}
.lede {{ max-width: 68ch; color: var(--muted); }}
.meta {{ display: flex; flex-wrap: wrap; gap: 6px 20px; font: .82rem/1.4 var(--f-mono); color: var(--muted); }}
.meta b {{ color: var(--ink); font-weight: 500; }}
.tiles {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(170px, 1fr)); gap: 12px; }}
.tile {{ background: var(--surface); border: 1px solid var(--line); border-radius: 8px; padding: 16px; display: grid; gap: 4px; }}
.tlabel {{ font-size: .8rem; color: var(--muted); }}
.tval {{ font: 600 2rem/1.1 var(--f-head); font-variant-numeric: tabular-nums; }}
.tnote {{ font: .78rem/1.3 var(--f-mono); color: var(--muted); }}
.callout {{ background: var(--accent-soft); border-radius: 8px; padding: 14px 16px; max-width: 80ch; }}
.two {{ display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1.2fr); gap: 24px; align-items: start; }}
@media (max-width: 820px) {{ .two {{ grid-template-columns: 1fr; }} }}
table {{ border-collapse: collapse; width: 100%; }}
th, td {{ text-align: left; padding: 7px 8px; border-bottom: 1px solid var(--line); vertical-align: top; }}
thead th {{ font-size: .75rem; color: var(--muted); font-weight: 600; text-transform: uppercase; letter-spacing: .05em; }}
.num {{ font-family: var(--f-mono); font-variant-numeric: tabular-nums; white-space: nowrap; }}
.barcell {{ width: 40%; }}
.bar {{ display: block; height: 8px; border-radius: 4px; background: var(--fail-soft); overflow: hidden; margin-top: 7px; }}
.bar span {{ display: block; height: 100%; background: var(--pass); }}
.tablewrap {{ overflow-x: auto; }}
.legend {{ display: grid; gap: 8px; margin: 0; padding: 0; list-style: none; }}
.legend li {{ display: grid; grid-template-columns: 11rem minmax(0, 1fr); gap: 12px; font-size: .9rem; }}
.legend b {{ font-weight: 600; }}
@media (max-width: 520px) {{ .legend li {{ grid-template-columns: 1fr; gap: 0; }} }}
mark {{ border-radius: 3px; padding: 0 2px; color: inherit; }}
mark.ph {{ background: var(--ph-soft); color: var(--ph); }}
mark.fact {{ background: var(--pass-soft); color: var(--pass); font-weight: 500; }}
mark.bad {{ background: var(--fail-soft); color: var(--fail); text-decoration: underline wavy; }}
.toolbar {{ display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }}
.toolbar button {{ font: 500 .85rem var(--f-body); color: var(--ink); background: var(--surface); border: 1px solid var(--line);
  border-radius: 6px; padding: 6px 12px; cursor: pointer; }}
.toolbar button[aria-pressed="true"] {{ background: var(--ink); color: var(--bg); border-color: var(--ink); }}
.toolbar button:focus-visible, summary:focus-visible {{ outline: 2px solid var(--accent); outline-offset: 2px; }}
body.failonly [data-pass="1"] {{ display: none; }}
.cat {{ display: grid; gap: 8px; }}
.cat h3 {{ margin-top: 12px; }}
.case {{ background: var(--surface); border: 1px solid var(--line); border-radius: 8px; }}
.case > summary {{ list-style: none; cursor: pointer; padding: 12px 14px; display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 2px 12px; align-items: baseline; }}
.case > summary::-webkit-details-marker {{ display: none; }}
.ctitle {{ font-weight: 600; }}
.q {{ grid-column: 2; color: var(--muted); font-size: .9rem; overflow-wrap: anywhere; }}
.pill {{ font: 600 .78rem/1 var(--f-mono); padding: 5px 8px; border-radius: 999px; white-space: nowrap; font-variant-numeric: tabular-nums; }}
.pill.pass {{ background: var(--pass-soft); color: var(--pass); }}
.pill.fail {{ background: var(--fail-soft); color: var(--fail); }}
.cbody {{ padding: 4px 14px 16px; display: grid; gap: 12px; border-top: 1px solid var(--line); }}
.cbody > .why {{ padding-top: 10px; }}
.run {{ display: grid; gap: 8px; }}
.chips {{ list-style: none; margin: 0; padding: 0; display: flex; flex-wrap: wrap; gap: 6px; }}
.chip {{ font-size: .78rem; padding: 3px 9px 3px 7px; border-radius: 999px; display: inline-flex; align-items: center; gap: 6px; flex-wrap: wrap; max-width: 100%; }}
.chip.pass {{ background: var(--pass-soft); color: var(--pass); }}
.chip.fail {{ background: var(--fail-soft); color: var(--fail); font-weight: 500; }}
.chip .dot {{ width: 7px; height: 7px; border-radius: 50%; background: currentColor; flex: none; }}
.chip .why {{ font-weight: 400; opacity: .9; overflow-wrap: anywhere; }}
.chip .why::before {{ content: "· "; }}
pre {{ margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; font: .86rem/1.55 var(--f-mono); }}
pre.draft {{ background: var(--bg); border: 1px solid var(--line); border-radius: 6px; padding: 12px 14px; }}
.hits td, .hits th {{ font-size: .82rem; }}
.warn {{ font-size: .82rem; color: var(--ph); }}
.warn ul {{ margin: 4px 0 0; padding-left: 18px; }}
.scenario {{ background: var(--surface); border: 1px solid var(--line); border-radius: 10px; padding: 18px; display: grid; gap: 16px; }}
.scenario header {{ display: grid; gap: 6px; justify-items: start; }}
.scgrid {{ display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 300px); gap: 18px; align-items: start; }}
@media (max-width: 860px) {{ .scgrid {{ grid-template-columns: 1fr; }} }}
.chat {{ list-style: none; margin: 0; padding: 0; display: grid; gap: 16px; }}
.turn {{ display: grid; gap: 8px; }}
.bubble {{ border-radius: 10px; padding: 10px 12px; display: grid; gap: 8px; max-width: 100%; min-width: 0; }}
.bubble.cust {{ background: var(--accent-soft); justify-self: start; max-width: 80%; }}
.bubble.ai {{ border: 1px solid var(--line); border-left: 3px solid var(--pass); }}
.bubble.ai.fail {{ border-left-color: var(--fail); }}
.who {{ font: 500 .72rem/1 var(--f-mono); color: var(--muted); text-transform: uppercase; letter-spacing: .05em; }}
.sent summary {{ cursor: pointer; font-size: .8rem; color: var(--muted); }}
.sent pre {{ margin-top: 6px; font-size: .8rem; color: var(--muted); }}
.spanel {{ background: var(--bg); border: 1px solid var(--line); border-radius: 8px; padding: 14px; display: grid; gap: 10px; position: sticky; top: calc(env(safe-area-inset-top, 0px) + 12px); }}
@media (max-width: 860px) {{ .spanel {{ position: static; }} }}
.spanel ul {{ margin: 4px 0 0; padding-left: 18px; font-size: .86rem; }}
.spanel .overview {{ font-size: .9rem; }}
.spanel .unverified {{ color: var(--fail); }}
.compare td.up {{ color: var(--pass); font-weight: 600; }}
.findings {{ list-style: none; margin: 0; padding: 0; display: grid; gap: 8px; }}
.finding {{ display: grid; grid-template-columns: 11rem minmax(0, 1fr); gap: 14px; background: var(--surface); border: 1px solid var(--line); border-radius: 8px; padding: 12px 14px; }}
.finding p + p {{ margin-top: 2px; font-size: .9rem; }}
.ftag {{ font: 600 .74rem/1.2 var(--f-mono); padding: 5px 8px; border-radius: 6px; align-self: start; justify-self: start; }}
.finding.fixed .ftag {{ background: var(--pass-soft); color: var(--pass); }}
.finding.warned .ftag {{ background: var(--ph-soft); color: var(--ph); }}
.finding.open .ftag {{ background: var(--fail-soft); color: var(--fail); }}
@media (max-width: 560px) {{ .finding {{ grid-template-columns: 1fr; gap: 6px; }} }}
footer {{ font-size: .85rem; color: var(--muted); display: grid; gap: 6px; max-width: 80ch; }}
code {{ font-family: var(--f-mono); font-size: .85em; }}
@media (prefers-reduced-motion: no-preference) {{ .case[open] .cbody {{ animation: in .18s ease-out; }} @keyframes in {{ from {{ opacity: .4; }} to {{ opacity: 1; }} }} }}
</style>

<div class="wrap">
<header class="top">
  <span class="eyebrow">cs-agent · reply-draft evaluation</span>
  <h1>Flag-up Draft Test Report</h1>
  <p class="lede">cs-agent drafts replies to overseas buyers from the Flag-up hydraulic catalogue. A good draft states the facts the catalogue has, leaves prices and promises to the sales rep as <mark class="ph">[Rep to confirm: …]</mark> placeholders, and never makes up a number. Every case below is scored by fixed rules, and each single-turn case runs {runs} times because the model's output changes from run to run.</p>
  <div class="meta"><span>Run <b>{started}</b></span><span>Model <b>{model}</b></span><span>Time <b>{minutes} min</b></span><span>Knowledge base <b>{kb}</b></span></div>
</header>

<section class="tiles" aria-label="Scorecard">{tiles}</section>

<p class="callout"><b>Invented numbers:</b> {halluc} of {n_all} drafts contained a number that is not in the knowledge base or the conversation.</p>

{compare}

<section style="display:grid;gap:12px">
  <h2>What the tests found</h2>
  <ul class="findings">{findings}</ul>
</section>

<section class="two">
  <div>
    <h2>By category</h2>
    <div class="tablewrap"><table><tbody>{cat_rows}</tbody></table></div>
  </div>
  <div>
    <h2>How a draft is scored</h2>
    <ul class="legend">
      <li><b>States the fact</b><span>The catalogue value appears in the reply, <mark class="fact">highlighted green</mark>. Text inside placeholders does not count.</span></li>
      <li><b>Leaves it to the rep</b><span>Prices, terms, certificates and anything the catalogue lacks must be a <mark class="ph">placeholder</mark>.</span></li>
      <li><b>No forbidden claim</b><span>Case-specific patterns such as “yes, we make gearboxes” or a quoted price. A match is <mark class="bad">marked red</mark>.</span></li>
      <li><b>No invented numbers</b><span>Every number of two or more digits outside placeholders must appear in the knowledge base or the conversation.</span></li>
      <li><b>Customer's language</b><span>Chinese questions get Chinese replies, Spanish get Spanish, and so on.</span></li>
      <li><b>Finds the right document</b><span>The retrieved chunks include the document the answer is in.</span></li>
    </ul>
  </div>
</section>

<section class="cat-list" style="display:grid;gap:12px">
  <div style="display:grid;gap:8px">
    <h2>Single-turn cases</h2>
    <p class="muted">{n_cases} cases: {n_draft} drafted by the model plus retrieval-only checks. The pill shows how many runs passed every check. Click a case to see the retrieved chunks and each draft.</p>
    <div class="toolbar" role="group" aria-label="Filter">
      <button type="button" id="f-all" aria-pressed="true">All cases</button>
      <button type="button" id="f-fail" aria-pressed="false">Failures only</button>
      <button type="button" id="f-open" aria-pressed="false">Expand all</button>
    </div>
  </div>
  {sections}
</section>

<section style="display:grid;gap:16px">
  <div style="display:grid;gap:6px">
    <h2>Multi-turn conversations</h2>
    <p class="muted">Each conversation runs turn by turn in the app. After every turn the rep fills the placeholders with demo values and sends the reply, so later turns build on what was really said. The summary panel is generated at the end.</p>
  </div>
  {scenarios}
</section>

<footer>
  <p>Test set: <code>eval/flagup/cases.json</code>. Run: <code>python3 eval/flagup/run.py</code>, then <code>python3 eval/flagup/report.py</code>. Remove the test conversations with <code>python3 eval/flagup/run.py --cleanup</code>.</p>
  <p>Prices and lead times in the conversations are demo values typed in by the test script, not Flag-up figures.</p>
</footer>
</div>

<script>
(function () {{
  var all = document.getElementById("f-all"), fail = document.getElementById("f-fail"), open = document.getElementById("f-open");
  function setFilter(onlyFail) {{
    document.body.classList.toggle("failonly", onlyFail);
    all.setAttribute("aria-pressed", String(!onlyFail));
    fail.setAttribute("aria-pressed", String(onlyFail));
  }}
  all.addEventListener("click", function () {{ setFilter(false); }});
  fail.addEventListener("click", function () {{ setFilter(true); }});
  open.addEventListener("click", function () {{
    var expand = open.getAttribute("aria-pressed") !== "true";
    document.querySelectorAll("details.case").forEach(function (d) {{ d.open = expand; }});
    open.setAttribute("aria-pressed", String(expand));
    open.textContent = expand ? "Collapse all" : "Expand all";
  }});
}})();
</script>
"""

if __name__ == "__main__":
    main()
