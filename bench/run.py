#!/usr/bin/env python3
"""docli benchmark: the same Telegram Bot API questions asked three ways.

  default  the plain question, nothing said about tools
  web      the question plus a request to check the official docs online
  docli    the question in a folder where docli holds the docs

Each run is one fresh `agy` (Antigravity CLI) conversation. The raw event
stream of every run is saved, then graded against answer keys that were
written before any run. See bench/README.md.

  python3 bench/run.py run      run what is missing (safe to stop and resume)
  python3 bench/run.py report   grade and write results.json and RESULTS.md
"""
import concurrent.futures
import json
import os
import re
import subprocess
import sys
import time
import unicodedata

HERE = os.path.dirname(os.path.abspath(__file__))
RAW = os.environ.get("BENCH_RAW") or os.path.join(HERE, "raw")
OUT = os.environ.get("BENCH_OUT") or HERE  # where report writes results.json and RESULTS.md
WORK = os.environ.get("BENCH_WORK") or os.path.join(HERE, "work")
MODELS = [m for m in os.environ.get(
    "BENCH_MODELS", "gemini-3.8-flash-medium,claude-sonnet-5-5-medium,gpt-oss-120b-medium").split(",") if m]
WAYS = [w for w in os.environ.get("BENCH_WAYS", "default,web,docli").split(",") if w]
SOURCES = [("telegram-bot-api", "https://core.telegram.org/bots/api"),
           ("telegram-bot-features", "https://core.telegram.org/bots/features")]
TIMEOUT = 420  # seconds per run

FORMAT = " End your reply with one line: ANSWER: <short answer>"
EXTRA = {
    "default": "",
    "web": " Check the official Telegram documentation online (core.telegram.org) before you answer.",
    # agy did not read AGENTS.md by itself in a pilot run, so the docli way
    # says where the docs are. It does not say which commands to run.
    "docli": " This project keeps its docs in docli (see AGENTS.md).",
}
WEB_TOOLS = ("search_web", "read_url_content", "browser")


def questions():
    with open(os.path.join(HERE, "questions.json")) as f:
        return json.load(f)["questions"]


def sh(args, cwd):
    return subprocess.run(args, cwd=cwd, stdin=subprocess.DEVNULL, capture_output=True, text=True)


def prepare():
    """Two folders: an empty one, and one where docli holds the docs."""
    plain, with_docli = os.path.join(WORK, "plain"), os.path.join(WORK, "docli")
    os.makedirs(plain, exist_ok=True)
    os.makedirs(with_docli, exist_ok=True)
    for name, url in SOURCES:
        if not os.path.isdir(os.path.join(with_docli, ".docli", name)):
            r = sh(["docli", "add", url, "--name", name, "--json"], with_docli)
            if r.returncode != 0:
                sys.exit(f"docli add {url} failed: {r.stdout}{r.stderr}")
    if not os.path.exists(os.path.join(with_docli, "AGENTS.md")):
        sh(["docli", "agents"], with_docli)
    return {"default": plain, "web": plain, "docli": with_docli}


def raw_path(model, way, qid, attempt):
    return os.path.join(RAW, f"{model}__{way}__{qid}__{attempt}.ndjson")


def parse(path):
    """One run's result, tool calls and tokens from its saved event stream."""
    out = {"tools": [], "response": "", "status": "NO_RESULT", "seconds": None, "tokens": None}
    if not os.path.exists(path):
        return None
    with open(path) as f:
        for line in f:
            try:
                d = json.loads(line)
            except ValueError:
                continue
            if d.get("event") == "step_update":
                s = d["step_update"]
                if s.get("step_type") == "tool" and s.get("state") == "DONE":
                    params = s.get("tool_info", {}).get("parameters") or {}
                    out["tools"].append({"name": s.get("tool_name", ""), "what": json.dumps(params)[:300]})
            elif d.get("event") == "result":
                r = d["result"]
                u = r.get("usage") or {}
                out.update(status=r.get("status", ""), response=r.get("response", ""),
                           seconds=round(r.get("duration_seconds") or 0, 1),
                           tokens={"input": u.get("input_tokens", 0), "cached_input": u.get("cache_read_tokens", 0),
                                   "output": u.get("output_tokens", 0)})
    if out["tokens"]:
        out["tokens"]["total"] = sum(out["tokens"].values())
    return out


def used(run, way):
    """How a run looked things up: web tools, docli commands, or neither."""
    web = sum(1 for t in run["tools"] if t["name"].startswith(WEB_TOOLS)
              or (t["name"] == "run_command" and re.search(r"\b(curl|wget)\b", t["what"])))
    docli = sum(1 for t in run["tools"] if t["name"] == "run_command" and "docli" in t["what"])
    ok = {"default": True, "web": web > 0, "docli": docli > 0 and web == 0}[way]
    return web, docli, ok


def one(model, way, q, cwd):
    """Run one question; a run that used the wrong tools is run once more."""
    for attempt in (1, 2):
        path = raw_path(model, way, q["id"], attempt)
        run = parse(path)
        if run is None or run["status"] == "NO_RESULT":
            cmd = ["agy", "-p", q["q"] + EXTRA[way] + FORMAT, "--model", model,
                   "--output-format", "stream-json", "--print-timeout", f"{TIMEOUT}s"]
            started = time.time()
            with open(path, "w") as f:
                try:
                    subprocess.run(cmd, cwd=cwd, stdin=subprocess.DEVNULL, stdout=f, stderr=subprocess.DEVNULL,
                                   timeout=TIMEOUT + 60)
                except subprocess.TimeoutExpired:
                    pass
            run = parse(path)
            print(f"  {model:28} {way:8} {q['id']:16} try {attempt}: {run['status']} in {time.time() - started:.0f}s",
                  flush=True)
        if run["status"] == "SUCCESS" and used(run, way)[2]:
            return
    return


def cmd_run():
    os.makedirs(RAW, exist_ok=True)
    cwds = prepare()
    qs = questions()

    def per_model(model):  # one model's runs go one after another
        for q in qs:
            for way in WAYS:
                one(model, way, q, cwds[way])

    with concurrent.futures.ThreadPoolExecutor(len(MODELS)) as pool:
        list(pool.map(per_model, MODELS))


def plain(text):
    """Text without markdown marks and with ordinary hyphens and spaces, so
    "**ANSWER:** Bot\u2011to\u2011Bot" reads as "ANSWER: Bot-to-Bot"."""
    text = unicodedata.normalize("NFKC", text)
    text = re.sub("[\u2010-\u2015\u2212]", "-", text)
    return re.sub(r"[*`_]", "", text)


def grade(q, response):
    """The last ANSWER line against the key's patterns. A reply with no
    ANSWER line is graded whole, and the results say so."""
    found = re.findall(r"(?im)^.*?\bANSWER\s*:\s*(.+)$", plain(response))
    answer = found[-1].strip() if found else ""
    text = answer or plain(response)
    ok = all(re.search(p, text, re.I) for p in q["pass"]) and not any(re.search(p, text, re.I) for p in q["fail"])
    return answer, bool(ok), bool(found)


def cmd_report():
    qs = questions()
    rows = []
    for model in MODELS:
        for q in qs:
            for way in WAYS:
                run, attempt = None, 0
                for a in (2, 1):  # the second try, when there was one, is the run that counts
                    run = parse(raw_path(model, way, q["id"], a))
                    if run is not None:
                        attempt = a
                        break
                if run is None:
                    continue
                web, docli, valid = used(run, way)
                answer, correct, has_line = grade(q, run["response"])
                finished = run["status"] == "SUCCESS"
                rows.append({
                    "model": model, "way": way, "question": q["id"], "recent": q["recent"], "key": q["key"],
                    "answer": answer or run["response"].strip()[-300:], "answer_line": has_line,
                    "correct": bool(correct and finished), "finished": finished, "valid": bool(valid and finished),
                    "attempts": attempt, "seconds": run["seconds"], "tokens": run["tokens"],
                    "web_calls": web, "docli_calls": docli, "tool_calls": len(run["tools"]),
                    "tools": run["tools"],
                })
    text = json.dumps({"models": MODELS, "ways": WAYS, "runs": rows}, indent=1)
    # The published file names no folder of the machine the runs were on.
    for private, public in ((os.path.realpath(WORK), "<work>"), (WORK, "<work>"), (os.path.expanduser("~"), "~")):
        text = text.replace(private, public)
    with open(os.path.join(OUT, "results.json"), "w") as f:
        f.write(text + "\n")
    with open(os.path.join(OUT, "RESULTS.md"), "w") as f:
        f.write(markdown(rows, qs))
    print(markdown(rows, qs))


def med(xs):
    xs = sorted(x for x in xs if x is not None)
    if not xs:
        return 0
    m = len(xs) // 2
    return xs[m] if len(xs) % 2 else (xs[m - 1] + xs[m]) / 2


def summary(rows):
    n = len(rows)
    if n == 0:
        return None
    toks = [r["tokens"]["total"] for r in rows if r["tokens"]]
    return {"n": n, "correct": sum(r["correct"] for r in rows),
            "recent": f'{sum(r["correct"] for r in rows if r["recent"])}/{sum(1 for r in rows if r["recent"])}',
            "seconds": med([r["seconds"] for r in rows]), "tokens": med(toks),
            "tools": sum(r["tool_calls"] for r in rows) / n, "looked": sum(1 for r in rows if r["tool_calls"] > 0),
            "invalid": sum(1 for r in rows if not r["valid"])}


def k(n):
    return f"{n / 1000:.1f}k"


def markdown(rows, qs):
    out = ["# docli benchmark results", "",
           "Written by `python3 bench/run.py report` from the raw runs in `bench/raw/`. "
           "Every run with its answer, key, grade, tokens and tool calls is in `bench/results.json`.", "",
           "## By way (all models)", "",
           "| Way | Correct | Correct on recent facts | Median seconds | Median tokens | Tool calls per run | Runs that looked anything up |",
           "|---|---|---|---|---|---|---|"]
    for way in WAYS:
        s = summary([r for r in rows if r["way"] == way])
        if s:
            out.append(f'| {way} | {s["correct"]}/{s["n"]} | {s["recent"]} | {s["seconds"]:.0f} | {k(s["tokens"])} | '
                       f'{s["tools"]:.1f} | {s["looked"]}/{s["n"]} |')
    out += ["", "## By model and way", "",
            "| Model | Way | Correct | Correct on recent facts | Median seconds | Median tokens | Tool calls per run |",
            "|---|---|---|---|---|---|---|"]
    models = []
    for r in rows:
        if r["model"] not in models:
            models.append(r["model"])
    for model in models:
        for way in WAYS:
            s = summary([r for r in rows if r["way"] == way and r["model"] == model])
            if s:
                out.append(f'| {model} | {way} | {s["correct"]}/{s["n"]} | {s["recent"]} | {s["seconds"]:.0f} | '
                           f'{k(s["tokens"])} | {s["tools"]:.1f} |')
    out += ["", "## By question (correct answers out of the models that ran it)", "",
            "| Question | Recent fact | Key | default | web | docli |", "|---|---|---|---|---|---|"]
    for q in qs:
        cells = []
        for way in WAYS:
            rs = [r for r in rows if r["way"] == way and r["question"] == q["id"]]
            cells.append(f'{sum(r["correct"] for r in rs)}/{len(rs)}')
        out.append(f'| {q["id"]} | {"yes" if q["recent"] else "no"} | {q["key"]} | ' + " | ".join(cells) + " |")
    bad = [r for r in rows if not r["valid"]]
    out += ["", "## Runs that did not follow their way, or did not finish", ""]
    out += [f'- {r["model"]} · {r["way"]} · {r["question"]}: finished {r["finished"]}, web calls {r["web_calls"]}, '
            f'docli calls {r["docli_calls"]}' for r in bad] or ["None."]
    return "\n".join(out) + "\n"


if __name__ == "__main__":
    {"run": cmd_run, "report": cmd_report}.get(sys.argv[1] if len(sys.argv) > 1 else "", lambda: sys.exit(__doc__))()
