# Next: local project docs as docli sources

Written 2026-11-28 from a Power (powerbot) session. Built in docli the same day against the criteria at the bottom.
Still open: Power's own setup (add its folders, change its `CLAUDE.md` line to "search docli"), left for a Power session.

## Why

Ali wants one place for documents an agent reads: docli. Today it holds outside docs only (Telegram, ElevenLabs).
A project's own docs (`.claude/docs`, `docs/`, memory notes) are plain files read with grep, with no index, no token sizes and no freshness.
The goal: an agent finds a fact about the local project as fast and as cheaply as a fact about Telegram, and can tell how fresh it is.
This is half of "no false claims": outside claims are checked in docli; local claims should have the same single lookup.

## What docli does today (checked 2026-11-28 with `docli --help`, `docli add --help`, `.docli/elevenlabs/source.yaml`)

- `docli add <url|file>` takes a file, but "reads one page per source". A folder of 33 files would need 33 sources.
- A source is `source.yaml` (`name`, `url`, `format`, `render`, `file_level`, `collapse_tokens`, `max_tokens`, `check_every`) plus `.meta/state.json` (`checked_at`, `fingerprint`, `stale`).
- Freshness: `docli list` prints "synced 29h ago"; `docli check` asks upstream; `--latest` checks, syncs if stale, then answers.
- Reads fall back to the global store (`~/.docli`) for sources the project lacks (docli `CLAUDE.md`).

## Changes needed

1. **A folder source.** `docli add <dir> --name <n>` makes one source from every markdown file under a folder (recursive, with include and ignore patterns saved in `source.yaml`). Each file keeps its own path inside the source; big files are still split by headings under the same token rules.
2. **Freshness for local files.** A local source is stale when any file's content hash differs from the last sync, or files were added or removed. The check is a hash walk, no network, so it fits inside the 1.5 s read budget and can run on every read. `--latest` re-indexes before answering.
3. **No copy that can drift (decide in the interview).** Either docli indexes the files in place (INDEX and metadata only, the source files stay the truth), or it writes split copies under `.docli/` as it does for web sources. In place means an edit is seen at once and nothing is stored twice; copies mean the same reading path for every source. Lean: in place for unsplit files, generated INDEX only.
4. **Search across local and outside sources in one call**, with each hit showing its source, kind (local or web) and age, so an answer can name the page and say how fresh it is.
5. **Doc against code staleness (the hard part).** A local doc can be up to date as a file and still wrong about the code. Idea: a doc's YAML header lists the code paths it describes (`covers: [backend/internal/plans/**]`); the source is flagged "may be stale" when those paths have commits newer than the doc's last edit (`git log`). Reported, never auto-fixed.
6. **`docli skill` and `docs/json.md`** updated so agents know local sources exist and how freshness is reported for them.
7. **Sizes and budgets.** `docli list --json` already has files and tokens per source; add per-file tokens for local sources so a project's context budget tool (`~/.claude/bin/ctxsize` on Ali's machine) can read them instead of counting itself.

## What stays out

- docli stays read-only for docs: it never edits a project's markdown.
- No "docs hub", no rendering, no server (docli `CLAUDE.md` rule: one job, cheap indexed local reads).
- Whether a project's memory notes (`.claude/memory`) become a source is a per-project choice, not docli's.

## First user: Power

`~/Projects/Go/powerbots/powerbot`: `.claude/docs` (33 files, about 69k tokens, one over its 3,000-token file budget), `docs/`, `.claude/memory/notes`. Its `CLAUDE.md` tells agents to grep a topic file when stuck; after this build that line becomes "search docli".

## Interview answers (2026-11-28)

- Storage: in place. The real files are the only copy; docli keeps an index and serves big files by section.
- `covers:` lives in the doc's YAML header and, optionally, in `source.yaml`; the header wins.
- A "may be stale" doc warns on every read and in `docli check`.
- One source per folder.
- The global store takes folder sources with `--global`.
- This build changes docli only. Power's repo is used read-only as evidence.

- docli is agent-agnostic: a new `docli agents` command writes a docli block into `AGENTS.md`; `docli skill` stays as an opt-in extra for Claude Code.

## Acceptance criteria (approved 2026-11-28)

Folder source

1. `docli add <dir> [--name n]` makes one source from every `.md`, `.markdown` and `.mdx` file under the folder, recursively. Dot-folders and `node_modules` inside it are skipped; symlinks are not followed. Default name: the folder's name.
2. `--include` and `--ignore` glob patterns (repeatable, `**` allowed) are saved in `source.yaml` and reused by every later read and `sync`.
3. `source.yaml` stores the folder relative to the project root when it is inside the project, else as an absolute path. `add --global <dir>` works and stores an absolute path.
4. `docli inspect <dir>` previews files, tokens, the largest file and the tree, and writes nothing.

In place

5. `.docli/<name>/` holds only `source.yaml`, `.meta/` and generated `INDEX.md` maps. No doc text is copied, and docli never writes inside the source folder.
6. A file whose size is at or under `collapse_tokens` (default 1500) is one entry. A bigger file is split by headings under the same token rules as web sources (`collapse_tokens`, `max_tokens`, `file_level`), as sections of that file.
7. `show <file>` of a small file returns the whole file; of a big file it returns an outline (sections with token sizes); `show <file>/<section>` or a section title returns only that section, with the exact text of the real file.
8. Every `show` reply for a local source names the real file and the line range (`origin`, `lines`), so an agent can open or edit the right place.
9. The sections of a file, joined in order, equal the file (a test checks this for every fixture file): nothing lost, nothing doubled.
10. `tree`, `search`, `show`, `list` and `browse` work on a folder source. `diff` and `changelog` on one return a `usage` error that says git holds the history.
11. `remove` deletes only the index under `.docli/`; the docs stay.

Freshness

12. Every read hashes the folder's files (no network) and answers from the files as they are now: an edit, a new file or a deleted file shows on the very next read, with no `sync`.
13. The saved index is refreshed by that read in the project store. In the global store a read rebuilds it in memory only; `sync --global` or `--latest` on that source saves it.
14. `sync <name>` re-indexes and reports added, changed and removed files. `check` reports the same counts without writing doc files.
15. The hash walk plus the answer stays under the 1.5 s read budget on Power's `.claude/docs` (33 files, about 69k tokens); the measured time goes in the report.

Search across local and web

16. One `search` call covers local and web sources. Each hit carries `source`, `source_kind` (`local` or `web`) and `updated_at` (local: the file's last commit time, or its modified time when it has uncommitted edits or no git; web: the last sync). The text output shows the same.
17. A hit in a local source gives `origin` and a `line` counted in the real file, so it matches `grep -n`.

Doc against code

18. A doc lists the code it describes as `covers: [paths or globs]` in its YAML header, relative to the git root. `source.yaml` can hold a `covers:` map (doc glob to paths) for docs without the header; the header wins.
19. A doc is "may be stale" when a covered path has a commit newer than the doc's last edit. It is reported, never fixed.
20. `show` of such a doc, a `search` that hits it, and `check` each add a stale note with status `may_stale`, the doc's path, the covered path that moved and both dates (text and `--json`).
21. Outside a git repo, or for a doc with no `covers`, there is no check and no note. Git results are cached per HEAD commit so later reads do not call git again.

Sizes

22. `docli list --files --json` adds, for folder sources, `file_tokens: [{path, tokens}]` per real file. `list` shows `source_kind` for every source.

Docs and safety

23. The agent guide, `docs/json.md`, `docs/config.md` and `README.md` describe folder sources, the new fields and the `may_stale` status, with no Claude-only wording or paths in new output, hints or examples.
26. `docli agents` adds or updates one marked docli block in the project's `AGENTS.md` (created when missing, the rest of the file untouched, a second run changes nothing). `docli skill` writes the same guide as a Claude Code skill and is described as optional.
24. Existing web sources behave as before: all current tests pass unchanged.
25. New tests cover criteria 1 to 22. Evidence in the report: `make test` and `make lint` output, plus a read-only run against Power's three folders (files, tokens, read times, a sample `show` and `search`).
