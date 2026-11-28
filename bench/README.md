# The docli benchmark

One question: when an agent needs a fact from outside docs, what does it cost to get it right?
The same questions are asked three ways, on three models, and every run is graded against a key.

Results of the last run: [RESULTS.md](RESULTS.md). Every run (answer, key, grade, seconds, tokens,
tool calls): [results.json](results.json).

## What is run

- **Questions:** 8 about the Telegram Bot platform ([questions.json](questions.json)). Six ask about
  things that changed recently (`getMe` now returns `BotFullInfo`, a bot can talk to another bot),
  two about limits that have been the same for years.
- **Answer keys:** written on 2026-11-28, before any run, each with the line of Telegram's docs it
  comes from.
- **Ways:**
  - `default`: the plain question. Nothing is said about tools; what the model does by itself is recorded.
  - `web`: the question plus "Check the official Telegram documentation online (core.telegram.org)
    before you answer."
  - `docli`: the question plus "This project keeps its docs in docli (see AGENTS.md).", in a folder
    where `docli add` has stored the Bot API reference and the Bot Features page and `docli agents`
    has written the `AGENTS.md` block. The prompt names no command.
- **Models:** `gemini-3.8-flash-medium`, `claude-sonnet-5-5-medium`, `gpt-oss-120b-medium`, as the
  Antigravity CLI (`agy` 1.5.19) names them. `BENCH_MODELS` picks others.
- **Runs:** 8 questions x 3 models x 3 ways = 72, each a fresh `agy -p` conversation with default
  permissions. `default` and `web` run in an empty folder.

## What is measured

- **Correct:** the run's last `ANSWER:` line against the key's patterns (`pass` must all match).
- **Seconds:** the run's duration as `agy` reports it.
- **Tokens:** input + cached input + output of the whole run, as `agy` reports them. Every turn of
  an agent sends its whole context again, so a run with more tool calls costs more tokens even when
  each result is small. `agy`'s own instructions are about 13k tokens of every turn.
- **Tool calls**, and which of them went online or called docli.
- A `web` run that never went online, or a `docli` run that never called docli (or went online), is
  run once more; if it does it again it is listed as invalid and counted as it is.

## Run it

```sh
make install     # docli on your PATH
make bench       # needs the agy CLI, signed in; about 20 minutes
```

It resumes: runs already saved in `bench/raw/` are not repeated. Delete `bench/raw/` to start over.

To run one way again without touching the published results (this is how `docli read` was measured):

```sh
BENCH_WAYS=docli BENCH_RAW=/tmp/b/raw BENCH_OUT=/tmp/b BENCH_WORK=/tmp/b/work python3 bench/run.py run
BENCH_WAYS=docli BENCH_RAW=/tmp/b/raw BENCH_OUT=/tmp/b BENCH_WORK=/tmp/b/work python3 bench/run.py report
```
The raw event streams stay on your machine (`bench/raw/` is not committed: they hold local paths).

## Limits, read before quoting a number

- 24 runs per way. One answer is 4 points; a gap of one or two answers is not a finding.
- One docs site, one agent CLI, one day. The web way depends on what a search engine returns that day.
- The models are not told to stay offline in the `default` way, and they mostly did not: see
  "Runs that looked anything up" in the results.
- The grader was corrected once after the first grading: it missed `**ANSWER:**` written in bold and
  non-breaking hyphens ("Bot‑to‑Bot"), and failed "BotFullInfo (previously User)". The keys did not
  change, and no run was repeated because of it.
- The results in this folder are from before `docli read` and the smaller search replies. The docli
  way run again with them: 23/24 correct, 256 s, 1.16M tokens, 45 tool calls (was 248 s, 1.43M, 55).
  The `AGENTS.md` block changed with it, so that rerun differs from the first in two things at once.
- In a pilot run `agy` did not open `AGENTS.md` by itself (it searched the web instead), which is why
  the docli way names it. An agent that loads `AGENTS.md` needs no such line.
