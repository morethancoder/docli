# docli --json

Every command run with `--json` prints one JSON object on stdout, and nothing else. Only
`browse` refuses `--json`, because it is the interactive TUI.

## Envelope

```json
{
  "ok": true,
  "command": "show",
  "data": { },
  "stale": [ ],
  "hint": "...",
  "error": { "code": "not_found", "message": "...", "details": null }
}
```

| field | meaning |
|---|---|
| `ok` | true on success. Exit code 0 when true, 1 when false. |
| `command` | the subcommand that ran. |
| `data` | the result. Its shape depends on the command (below). Left out on error. |
| `stale` | stale-check notes for the sources the command read. Always present, maybe `[]`. |
| `hint` | a next step for the agent, when docli has one (e.g. a search found nothing: which pages are downloaded and how to add more). Left out otherwise. |
| `error` | present only when `ok` is false. |

### Error codes

| code | when |
|---|---|
| `usage` | bad flags or arguments, unknown command, more than one source where one is needed |
| `empty` | no sources in the docs folders yet (the message names the project folder and the global store) |
| `not_found` | no source, section or file matches the reference. For a section, `details` lists the closest ones (`source`, `path`, `title`) when there are any |
| `ambiguous` | several sections match. `details` lists them (`source`, `path`, `title`) |
| `coverage` | the split would lose or duplicate text, so nothing was written. For `add`, `details` is the coverage object; for `inspect`, it is the whole preview (`inspect` data below) |
| `error` | anything else (network, parse, disk) |

### Stale notes

```json
{ "source": "telegram-bot-api", "scope": "project", "status": "stale", "checked_at": "2026-11-10T09:12:03Z", "message": "..." }
```

`scope` says which copy was checked: `project` or `global`. For a global source, the message
suggests `docli sync --global <source>`.

`status` is one of these:

- `fresh`: the last check found no change.
- `stale`: the docs changed upstream. Run `docli sync <source>`, or add `--latest` to the read.
- `pending`: the check did not finish within the budget (1.5 s). It goes on in the background,
  and the result shows on the next command.
- `error`: the check failed (for example, the network was down).
- `may_stale`: a local doc may be wrong about the code. One of the paths in its `covers` list has
  a git commit newer than the doc's last edit. The note adds `path` (the doc, inside its folder),
  `covers` (the path that moved), `code_changed_at` and `doc_changed_at`. It comes with `show` of
  that doc, a `search` that hits it, and `check`. Check the doc against the code; docli never
  edits docs.

A folder source is never `pending`: reads use the files as they are now. For one, `check` says
`fresh` (the saved index matches the folder) or `stale` (files were added, changed or removed since
it was saved; reads are already current, and `docli sync` saves the index).

A check never changes the stored files. Only `sync`, `add` and `--latest` write. `--latest` writes
to a global source only when the command works on that one source (named, or the source a `show`
answer came from); over many sources it syncs the project's alone.

`sync` with no source and no `--global` syncs only the project's sources. It adds a `stale` note
for each global source whose last check found it stale, with the `docli sync --global` command.

## Scope

docli reads from two stores: the project's `./.docli`, and the global store (`~/.docli`, or
`$DOCLI_HOME`, which must be absolute or start with `~/`; a relative one is a `usage` error). `scope` is `"project"` or `"global"` and says which store a result came from.
With `--path`, results are `project`. With `--global`, or when docli runs in the home folder, they
are `global`. A source that is in both stores resolves to the project copy.

## Data by command

| command | `data` |
|---|---|
| `add` | `{source, scope, source_kind, version, changed, added[], changed_files[], removed[], files_written, files, tokens, dir, parser, rendered, note?, coverage, warnings[], suggestions?[], folder?, site?}`. A site source (`--site`) has `site: {found_by: "sitemap"\|"links", under, found, pages, skipped: [{url, why: "load"\|"coverage"\|"empty", reason}]}`: `found` pages are under the prefix, `pages` are in the source, and each skipped page says why (it did not load; its split fails the coverage check, which `--force` overrides; or it has no text of its own). The exit code is 0 as long as one page was added |
| `sync` | a list of `add` objects, one per source. A site source is found again page by page; when a page it already holds does not load, the sync fails and writes nothing (`--force` writes without that page) |
| `inspect` | `{source (rules), saved, parser, rendered, note?, title, headings{h2: n}, files, folders, tokens, largest?, coverage, warnings[], tree[], suggestions?[], site?}`; `site` as in `add`, for `inspect <url> --site` |
| `list` | `[{name, scope, source_kind, shadowed?, title, url, dir, version, files, tokens, synced_at, file_tokens?[]}]`, project sources first; `shadowed: true` marks a global copy hidden by a project source of the same name. `--files` adds `file_tokens: [{path, tokens}]`, one per real file of a folder source. A site source is a `web` source whose `url` is the address it was added with |
| `tree` | `[{name, path, title, kind, tokens, items?, children?[], more?}]`, folders first after `_overview.md` |
| `show` (`[source] <ref>`) | `{source, scope, source_kind, path, file, title, kind, tokens, bytes, version?, source_url, content, updated_at, origin?, lines?}`. `content` is the whole file, YAML header included |
| `search` | `[{source, scope, source_kind, updated_at, path, title, kind, tokens, match: "name"\|"content"\|"words", words?[], line?, snippet?, more?[], origin?}]`, project hits first, then global hits, each group best first (`--limit` cuts the combined list: 10 by default, 0 for all; when hits are cut, `hint` says how many there were); `line` counts from the top of the stored file, header included. `content` means the phrase is on one line; `words` is weaker: the file has at least two of the query's words, apart (`words` lists which; question words such as "how" and words under 3 letters are not counted), so a query written as a question still finds the best few sections. `more` is up to 2 further matching lines `{line, snippet}`, on the best 5 hits only. A word also matches without its ending ("failed" finds "fails"). Order in a group: an exact title, a table row named by the query (a field or parameter: that row is the `snippet`), other name hits, phrase in a heading, phrase in text, words; within one of these, the file with more matching lines first. `words` hits go by how many of the words the file has and how rare each is, a word in the title counting 3 times and one in a heading twice; hits with under half of what the best one has are left out |
| `read` | `{query, tokens, sections: [{source, scope, path, title, kind, tokens, partial?, source_kind, updated_at, content}], others: [{source, path, title, tokens}]}`: a search, then the text (no YAML header) of the best hits up to `--budget` tokens (1500): the best hit always, cut to the lines around the match and marked `partial` when it is larger; up to 2 more hits while they fit; the rest of the best 8 in `others`. Without `--json` it prints the sections as plain text, which is the smaller reply. |
| `diff` | `{source, since_version, current_version, versions[], files: [{path, title, status: added\|changed\|removed, diff}]}` |
| `changelog` | `[{date: "YYYY-MM-DD", title, path, items[]}]`, newest first |
| `check` | a list of stale notes, one per source checked |
| `remove` | `{removed}` (the source name) |
| `agents` | `{path, changed, created}` |
| `skill` | `{path}` |
| `version` | `{version, commit, date, go, os, arch}` |
| `update` | `{current, latest, newer, updated, path?, url?, check_only}` |

`suggestions` is `[{url, why}]`. It appears only when an HTML page outside any docs path
(`/docs`, `/guide`, `/components` …) split into 12 files or fewer, which usually means a landing
page. It lists whole-docs files the site serves (`/llms-full.txt`, `/llms.txt`, `/docs.md`) and
doc-like links on the page.

`coverage` is `{source_words, output_words, missing, duplicated, examples?[], ok}`. It compares
the words in the source text with the words written to files, and a split is accepted only when
`ok` is true.

## Folder sources

`source_kind` is `web` for anything fetched and `local` for a folder source (`docli add <folder>`),
which is indexed in place: no copies, and every read sees the files as they are now.

- `add` and `sync`: `added`, `changed_files` and `removed` list real files, `files` counts real
  files, `folder` is the folder indexed, `parser` is `folder`, and `coverage.ok` is always true
  (sections are line ranges of the file, so nothing can be lost).
- `show`: `origin` is the real file (a path inside the folder), `lines` its line range (`"19-25"`),
  `file` its full path. `content` is docli's header followed by those lines exactly as they are on
  disk. A file over `collapse_tokens` returns its outline instead (`kind: index`, with `origin`);
  ask for `<file>.md/<section>` to get one section.
- `search`: a local hit has `origin`, and `line` counts in that real file, so it matches `grep -n`.
- `updated_at`: a local doc's last git commit, or the file's modified time when it has uncommitted
  edits or is outside git. For a web source it is the last sync.
- `diff` and `changelog` on a folder source are `usage` errors: the history is in git.

## Stored file header

Every stored `.md` file starts with a YAML header:

```yaml
---
title: sendMessage
kind: method
source: https://core.telegram.org/bots/api#sendmessage
path: available-methods/sendMessage.md
parent: available-methods/INDEX.md
version: 1          # the version this file last changed in (not on INDEX files)
items: 142          # INDEX files only: entries listed
hash: 3f0c...       # content hash, used by sync
tokens: 864         # estimated tokens of the body
origin: auth.md     # folder sources only: the real file this entry comes from
lines: 19-25        # folder sources only: its lines in that file
---
```

For a folder source this header is made on read and is not on disk: the real file is untouched.
