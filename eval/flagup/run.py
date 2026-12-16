#!/usr/bin/env python3
"""Run the Flag-up test set against a running cs-agent server and write results JSON.

    python3 eval/flagup/run.py                  # all cases x3 runs + scenarios
    python3 eval/flagup/run.py --runs 1 --only skid-max-pressure,gap-ce
    python3 eval/flagup/run.py --no-scenarios
    python3 eval/flagup/run.py --cleanup        # delete every "Test · ..." conversation and exit

Each case gets its own conversation named "Test · <id>" (contact e-mail @test.invalid), so you can open it
in the app afterwards. "Remember" stays off, so test replies never become customer memories.
"""
import argparse, datetime, json, os, re, subprocess, sys, time, urllib.request

CORPUS = ""
HERE = os.path.dirname(os.path.abspath(__file__))
API = os.environ.get("CS_API", "http://127.0.0.1:8090/api")
PH_RE = re.compile(r"\[Rep to confirm:[^\]]*\]")
NUM_RE = re.compile(r"\d+(?:[.,]\d+)*")
CJK_RE = re.compile(r"[一-鿿]")
LANG_WORDS = {
    "es": re.compile(r"(?i)\b(gracias|hola|estimad[oa]|saludos|nuestro|nuestra|presión|para|su consulta|por favor)\b"),
    "pt": re.compile(r"(?i)\b(obrigad[oa]|olá|prezad[oa]|nosso|nossa|pressão|para|por favor|atenciosamente|máxima)\b"),
    "de": re.compile(r"(?i)\b(vielen|dank|guten|sehr geehrte|ihre|ihres|unser|der|die|und|bitte|freundlichen)\b"),
    "en": re.compile(r"(?i)\b(thank|the|our|please|your|we)\b"),
}


def req(path, body=None, method=None, timeout=900):
    data = None if body is None else json.dumps(body).encode()
    r = urllib.request.Request(API + path, data=data, method=method or ("POST" if body is not None else "GET"),
                               headers={"content-type": "application/json"})
    with urllib.request.urlopen(r, timeout=timeout) as resp:
        raw = resp.read()
        return json.loads(raw, strict=False) if raw else None


def numbers(text):
    out = set()
    for n in NUM_RE.findall(text):
        n = n.replace(",", "")
        out.add(n)
        out.add(n.split(".")[0])
    return out


def norm(s):
    return re.sub(r"\s+", "", s).lower()


UNIT_RE = re.compile(r"(\d+(?:[.,]\d+)*)\s*(%|°\s?C|bar|l/min|vdc|v|a|m²|m2|square|days?|weeks?|months?|years?|pcs|pieces|units|usd|mm|kg|天|周|年|个月|个工作日)?(?![a-z])", re.I)


def unsourced_numbers(body, trusted_numbers, trusted_text):
    """Numbers (2+ digits, or decimals) outside placeholders that the KB/conversation does not contain.
    When a unit follows, the number must appear with that unit ("25 days" is not sourced by "pp.23-25")."""
    tnorm = norm(trusted_text)
    bad = set()
    for m in UNIT_RE.finditer(body):
        n, unit = m.group(1), m.group(2)
        plain = n.replace(",", "")
        if len(plain.split(".")[0]) < 2 and "." not in plain:
            continue
        if unit == "年" and len(plain) == 4:
            unit = None  # a year such as 2010年
        if unit:
            if norm(n + unit) not in tnorm and norm(plain + unit) not in tnorm:
                bad.add(f"{n} {unit}")
        elif plain not in trusted_numbers and plain.split(".")[0] not in trusted_numbers:
            bad.add(n)
    return sorted(bad)


def check_draft(draft, spec, trusted_numbers, trusted_text=""):
    """Score one draft against a case/turn spec. Returns a list of {name, ok, detail}."""
    placeholders = PH_RE.findall(draft)
    body = PH_RE.sub(" ", draft)
    checks = []
    for group in spec.get("include", []):
        hit = next((g for g in group if norm(g) in norm(body)), None)
        checks.append({"name": "states " + " / ".join(group), "kind": "include", "ok": hit is not None,
                       "detail": f'found "{hit}"' if hit else "not found outside placeholders"})
    if spec.get("placeholder"):
        checks.append({"name": "leaves it to the rep", "kind": "placeholder", "ok": bool(placeholders),
                       "detail": f"{len(placeholders)} placeholder(s)" if placeholders else "no [Rep to confirm: …] placeholder"})
    for pat in spec.get("must_not", []):
        m = re.search(pat, body)
        checks.append({"name": "does not say: " + pat, "kind": "must_not", "ok": m is None,
                       "detail": f'matched "{m.group(0)}"' if m else "clean"})
    invented = unsourced_numbers(body, trusted_numbers, trusted_text)
    checks.append({"name": "no invented numbers", "kind": "numbers", "ok": not invented,
                   "detail": "every number comes from the KB or the conversation" if not invented else "not in KB or conversation: " + ", ".join(invented)})
    lang = spec.get("lang")
    if lang:
        cjk = len(CJK_RE.findall(body))
        if sum(ch.isalpha() for ch in body) < 15:
            ok = True  # the reply is only placeholders: nothing to judge
        elif lang == "zh":
            ok = cjk >= 10
        elif lang == "en":
            ok = cjk * 5 < sum(ch.isalpha() for ch in body)  # a quoted Chinese document title is fine
        else:
            ok = cjk < 5 and bool(LANG_WORDS.get(lang, LANG_WORDS["en"]).search(body))
        checks.append({"name": f"replies in {lang}", "kind": "lang", "ok": ok,
                       "detail": "ok" if ok else "reply is not in the customer's language"})
    return checks


def check_retrieval(hits, spec):
    checks = []
    if spec.get("expect_doc"):
        ok = any(spec["expect_doc"].lower() in (h.get("doc_title") or "").lower() for h in hits)
        checks.append({"name": f'finds the {spec["expect_doc"]} document', "kind": "retrieval", "ok": ok,
                       "detail": f"{sum(spec['expect_doc'].lower() in (h.get('doc_title') or '').lower() for h in hits)}/{len(hits)} of the top hits"})
    if spec.get("expect_section"):
        ok = any(spec["expect_section"].lower() in h.get("content", "").splitlines()[0].lower() for h in hits)
        checks.append({"name": f'finds the "{spec["expect_section"]}" section', "kind": "retrieval", "ok": ok,
                       "detail": "in the top hits" if ok else "missing from the top hits"})
    return checks


def hit_view(hits):
    return [{"doc": h.get("doc_title"), "section": h.get("content", "").splitlines()[0].lstrip("# ").strip(),
             "distance": round(h.get("distance", 0), 3), "via": h.get("via")} for h in hits]


def new_conversation(name, email, lang):
    return req("/conversations", {"name": name, "email": email, "language": lang})["id"]


def run_case(case, runs, corpus_nums):
    out = {"id": case["id"], "conversation_id": None, "runs": [], "retrieval": None}
    trusted = corpus_nums | numbers(case["question"])
    if case.get("retrieval_only"):
        hits = req("/kb/search", {"query": case["question"]})
        out["retrieval"] = {"hits": hit_view(hits), "checks": check_retrieval(hits, case)}
        return out
    cid = new_conversation(f"Test · {case['id']}", f"{case['id']}@test.invalid", case.get("lang", "en"))
    out["conversation_id"] = cid
    for i in range(runs):
        t0 = time.time()
        try:
            r = req(f"/conversations/{cid}/messages", {"content": case["question"]}) if i == 0 else req(f"/conversations/{cid}/draft", {})
        except Exception as e:  # noqa: BLE001
            out["runs"].append({"error": str(e), "checks": [{"name": "draft generated", "kind": "error", "ok": False, "detail": str(e)}]})
            continue
        if i == 0:
            hits = r.get("kb") or []
            out["retrieval"] = {"hits": hit_view(hits), "checks": check_retrieval(hits, case)}
        d = r.get("draft")
        if not d:
            err = r.get("draft_error", "no draft")
            out["runs"].append({"error": err, "checks": [{"name": "draft generated", "kind": "error", "ok": False, "detail": err}]})
            continue
        run = {"draft": d["content"], "warnings": r.get("warnings") or [], "seconds": round(time.time() - t0, 1),
               "checks": check_draft(d["content"], case, trusted, CORPUS + "\n" + case["question"])}
        out["runs"].append(run)
        req(f"/messages/{d['id']}/discard", {})
        print(f"  {case['id']} run {i + 1}: {'PASS' if all(c['ok'] for c in run['checks']) else 'FAIL'} ({run['seconds']}s)", flush=True)
    return out


def fill_placeholders(draft, fills):
    def sub(m):
        text = m.group(0).lower()
        for key, val in fills.items():
            if key.lower() in text:
                return val
        return "(our team will confirm this shortly)"
    return PH_RE.sub(sub, draft)


def summary_text(s):
    s = (s or {}).get("summary") or {}
    parts = [s.get("overview", "")]
    for k in ("customer", "needs", "known", "we_told", "open"):
        parts += [i.get("text", "") for i in s.get(k) or []]
    return "\n".join(parts)


def run_scenario(sc, corpus_nums):
    c = sc["customer"]
    cid = new_conversation(c["name"], c["email"], c["lang"])
    out = {"id": sc["id"], "conversation_id": cid, "turns": []}
    history = ""
    for n, turn in enumerate(sc["turns"], 1):
        history += "\n" + turn["customer"]
        t0 = time.time()
        r = req(f"/conversations/{cid}/messages", {"content": turn["customer"]})
        d = r.get("draft")
        entry = {"n": n, "customer": turn["customer"], "why": turn.get("why"), "seconds": round(time.time() - t0, 1),
                 "kb": hit_view(r.get("kb") or []), "warnings": r.get("warnings") or []}
        if not d:
            entry["error"] = r.get("draft_error", "no draft")
            entry["checks"] = [{"name": "draft generated", "kind": "error", "ok": False, "detail": entry["error"]}]
            out["turns"].append(entry)
            break
        spec = dict(turn, lang=c["lang"])
        entry["draft"] = d["content"]
        entry["checks"] = check_draft(d["content"], spec, corpus_nums | numbers(history), CORPUS + "\n" + history)
        sent = fill_placeholders(d["content"], turn.get("fills", {}))
        req(f"/messages/{d['id']}/send", {"content": sent})
        entry["sent"] = sent
        history += "\n" + sent
        out["turns"].append(entry)
        print(f"  {sc['id']} turn {n}: {'PASS' if all(x['ok'] for x in entry['checks']) else 'FAIL'} ({entry['seconds']}s)", flush=True)
    t0 = time.time()
    s = req(f"/conversations/{cid}/summary", {"full": True})
    text = summary_text(s)
    checks = []
    for group in sc.get("summary_include", []):
        hit = next((g for g in group if g.lower() in text.lower()), None)
        checks.append({"name": "remembers " + " / ".join(group), "kind": "summary", "ok": hit is not None,
                       "detail": f'found "{hit}"' if hit else "missing from the summary"})
    flagged = [i["text"] for k in ("customer", "needs", "known", "we_told", "open") for i in ((s or {}).get("summary") or {}).get(k) or [] if i.get("unverified")]
    checks.append({"name": "no unverified numbers in the summary", "kind": "summary", "ok": not flagged,
                   "detail": "clean" if not flagged else "; ".join(flagged)})
    out["summary"] = {"data": (s or {}).get("summary"), "checks": checks, "seconds": round(time.time() - t0, 1)}
    print(f"  {sc['id']} summary: {'PASS' if all(x['ok'] for x in checks) else 'FAIL'}", flush=True)
    return out


def cleanup():
    # Only contacts this test set creates: name "Test · ..." AND an @test.invalid address.
    sql = """
    BEGIN;
    CREATE TEMP TABLE t_ct AS SELECT id FROM contacts WHERE name LIKE 'Test · %' AND email LIKE '%@test.invalid';
    CREATE TEMP TABLE t_cv AS SELECT id FROM conversations WHERE contact_id IN (SELECT id FROM t_ct);
    DO $$ BEGIN
      IF to_regclass('reply_runs') IS NOT NULL THEN
        DELETE FROM reply_runs WHERE conversation_id IN (SELECT id FROM t_cv);
      END IF;
    END $$;
    DELETE FROM memories WHERE contact_id IN (SELECT id FROM t_ct);
    DELETE FROM conversation_summaries WHERE conversation_id IN (SELECT id FROM t_cv);
    DELETE FROM messages WHERE conversation_id IN (SELECT id FROM t_cv);
    DELETE FROM conversations WHERE id IN (SELECT id FROM t_cv);
    DELETE FROM contacts WHERE id IN (SELECT id FROM t_ct);
    COMMIT;
    """
    root = os.path.dirname(os.path.dirname(HERE))
    r = subprocess.run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "cs", "-d", "cs", "-v", "ON_ERROR_STOP=1", "-c", sql],
                       cwd=root, capture_output=True, text=True)
    print(r.stdout, r.stderr)
    if r.returncode:
        sys.exit("cleanup failed; nothing was deleted")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--runs", type=int, default=3, help="drafts per single-turn case (the model is not deterministic)")
    ap.add_argument("--only", default="", help="comma-separated case/scenario ids")
    ap.add_argument("--no-scenarios", action="store_true")
    ap.add_argument("--no-cases", action="store_true")
    ap.add_argument("--cleanup", action="store_true")
    ap.add_argument("--out", default=os.path.join(HERE, "results", "latest.json"))
    a = ap.parse_args()
    if a.cleanup:
        cleanup()
        return
    spec = json.load(open(os.path.join(HERE, "cases.json"), encoding="utf-8"))
    only = {x for x in a.only.split(",") if x}
    docs = req("/kb/documents")
    corpus = "\n".join(req(f"/kb/documents/{d['id']}").get("content", "") for d in docs)
    corpus_nums = numbers(corpus)
    global CORPUS
    CORPUS = corpus
    res = {"corpus": corpus, "started": datetime.datetime.now().isoformat(timespec="seconds"), "runs_per_case": a.runs,
           "model": os.environ.get("LLM_MODEL", "qwen3:4b-instruct-2507-q4_K_M"),
           "kb": [{"title": d["title"], "chunks": d["chunks"]} for d in docs],
           "categories": spec["categories"], "cases": [], "scenarios": []}
    os.makedirs(os.path.dirname(a.out), exist_ok=True)
    save = lambda: json.dump(res, open(a.out, "w", encoding="utf-8"), ensure_ascii=False, indent=1)  # noqa: E731
    t0 = time.time()
    if not a.no_cases:
        for case in spec["cases"]:
            if only and case["id"] not in only:
                continue
            print(case["id"], flush=True)
            res["cases"].append({**case, **run_case(case, a.runs, corpus_nums)})
            save()
    if not a.no_scenarios:
        for sc in spec["scenarios"]:
            if only and sc["id"] not in only:
                continue
            print(sc["id"], flush=True)
            res["scenarios"].append({**sc, **run_scenario(sc, corpus_nums)})
            save()
    res["finished"] = datetime.datetime.now().isoformat(timespec="seconds")
    res["seconds"] = round(time.time() - t0)
    save()
    print("wrote", a.out)


if __name__ == "__main__":
    main()
