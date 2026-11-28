# Next: a benchmark and a README that says why docli exists

Written 2026-11-28 and built the same day (results in `bench/`, README rewritten). Interview answers: mid tier models (Gemini 3.8 Flash, Claude Sonnet 5.5, GPT-OSS 120B,
all Medium) through the Antigravity CLI (`agy`); 8 questions; MIT license; commit and push when done.

## Acceptance criteria

1. `make bench` runs a fixed pipeline (a script, no agent in charge): 8 Telegram Bot API questions x 3 models
   x 3 ways = 72 runs through `agy`, each a fresh conversation, and saves every run's raw output under `bench/`.
2. The three ways: **default** (the plain question, nothing said about tools; whatever the model does by
   itself is recorded), **web** (the question plus a request to check the official docs online), **docli** (the
   plain question in a folder with the Bot API added by docli today and docli's AGENTS.md block). No docli in
   the folder for the first two. The tool log of each run is saved; a web run that did not go online, or a
   docli run that did not call docli, is run once more and marked invalid if it happens again.
3. The questions and their answer keys are written before any run, each key quoted from the current Bot API
   page. At least 3 ask about things that changed recently, where a model that answers without looking is likely out of date
   (such as whether a bot can message another bot).
4. Each run ends with one `ANSWER:` line. A script grades it against the key; the results file lists every
   answer next to its key and grade, so anyone can recheck.
5. Per run: correct or not, seconds, tokens (input + cached input + output), tool calls. Reported per way and
   per model, with totals, and the size of what each way puts in context.
6. One more measured number, apart from the agents: the tokens of the whole Bot API page against the tokens of
   one `docli show`, since that ratio is the claim "N times cheaper". The README states only measured numbers
   (no "140x" unless the run shows it), with the date, the models and the limits of the test.
7. The README is rewritten: why docli exists (docs have no stopping point after a search hit; outside docs are
   not on disk), the benchmark and how it works, how to set it up, a section for agents (install, use, and the
   block for a global AGENTS.md: outside docs always through docli, local docs optional), and a call to star
   with a star badge and star-history chart.
8. An MIT `LICENSE` is added. Tests and lint still pass. Everything is committed and pushed.

## Built differently from the criteria

- Criterion 1: the raw event streams are saved in `bench/raw/` but not committed, because they hold paths of
  the machine they ran on. `bench/results.json` has every run without those paths.
- Criterion 4: the grader was corrected once after the first grading (bold `**ANSWER:**`, non-breaking
  hyphens, "BotFullInfo (previously User)"). Keys unchanged, no run repeated. Said in `bench/README.md`.
