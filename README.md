# docli

Download a docs site once, split it into small Markdown files with YAML headers, and read only
the one you need.

docli is for agents that need docs without reading a whole page into context. It fetches the
docs into `.docli/` in your project, with one file per method, type or section. It also writes an
`INDEX.md` map at every folder level. A read costs a few hundred tokens instead of the whole
site. Humans get the same files, styled output and a terminal UI.

```
$ docli add https://core.telegram.org/bots/api
✓ telegram-bot-api v1 · 648 files · 155k tok → .docli/telegram-bot-api
  parsed as html
  coverage ok: all 82118 source words are in exactly one file

$ docli show sendMessage
---
title: sendMessage
kind: method
source: https://core.telegram.org/bots/api#sendmessage
path: available-methods/sendMessage.md
parent: available-methods/INDEX.md
version: 1
hash: b7cc59eb1321ca0e
tokens: 864
---

# sendMessage

Use this method to send text messages. On success, the sent [Message](../available-types/Message.md) is returned.
...
```

## Install

Download the archive for your system from the
[latest release](https://github.com/morethancoder/docli/releases/latest) (macOS, Linux and
Windows, amd64 and arm64), unpack it and put `docli` on your `PATH`. Then `docli update`
keeps it current: it downloads the newest release, checks its SHA-256 against the release's
`checksums.txt`, and replaces the binary. `docli update --check` only reports.

With Go 1.27+:

```sh
go install github.com/morethancoder/docli/cmd/docli@latest
```

Or from a clone: `make build` writes `bin/docli`, and `make install` installs it.
Docs built by JavaScript also need Chrome or Chromium; set `DOCLI_CHROME` to its path if
docli can't find it.

## What it does

- **Splits by structure.** Headings become folders and files. Every file has a YAML header (title, kind,
  source URL, version, tokens), and every folder has an `INDEX.md` with a one-line summary
  and token count per entry. Links between sections become relative file links.
- **Loses no text.** Each split is checked word by word against the source and is refused
  if anything would be lost or duplicated.
- **Handles several source types:** static HTML, pages built by JavaScript (headless Chrome), and
  Markdown / `llms.txt`.
- **Syncs only what changed.** `docli sync` rewrites only the files that changed and records a version
  with diffs, so `docli diff --since 2026-11-01` works without git. Commit `.docli/` and git
  tracks the docs too.
- **Never syncs on its own.** A read checks upstream within a 1.5 s budget; slower
  checks go on in the background and report on the next command. `--latest` checks, syncs, then
  answers.
- **Reads changelogs.** `docli changelog` lists a source's dated changelog entries (for example,
  Telegram's "Recent changes").
- **Shares docs across projects.** `docli add --global <url>` stores docs in `~/.docli` (or
  `$DOCLI_HOME`). Every project can read them, and they stay local.
- **Indexes your own docs in place.** `docli add docs --name project-docs` makes one source from a
  folder of markdown. Nothing is copied: reads see the files as they are now, and a big file is
  served one section at a time. See [Local folders](#local-folders).

## Commands

```
add <url|file>      download a source and split it into indexed files
add <url> --site    every docs page of a site under the URL's path, as one source
add <folder>        index a local folder of markdown in place (no copies)
inspect <url|name>  preview the split (tree, sizes, coverage) without writing
sync [name...]      re-fetch and rewrite only what changed
list                sources in this project and the global store
tree [source]       folders and files of a source
show <ref>          one section by title, path or folder (folder → its INDEX)
search <query>      by name first, then by content
diff [source]       changes since a version or date
changelog [source]  the source's own dated changelog
check [name...]     check for upstream changes and stale local docs now (never syncs)
browse [source]     interactive terminal UI
remove <name>       delete a source (a folder source: only its index)
agents              add docli's guide to AGENTS.md, for any coding agent
skill               the same guide as a Claude Code skill (optional)
version             version, commit, build date and platform
update              replace docli with the latest release (--check only reports)
```

Global flags: `--json`, `--path <dir>` (default `./.docli`), `--global`, `--latest`, `--no-check`.

### Project and global docs

- `./.docli` holds the project's docs. The global store, `~/.docli` (or `$DOCLI_HOME`, an absolute
  path or one starting with `~/`), holds docs that many projects use.
- Reads (`show`, `search`, `tree`, `diff`, `changelog`, `check`, `browse`, `list`) look in the project
  first, then in the global store for sources the project doesn't have. If a name is in both stores,
  the project copy is used, and `list` marks the global copy as shadowed.
- Writes (`add`, `sync`, `remove`, `inspect --save`, `skill`) touch only the project unless
  `--global` is given. `docli sync` with no name syncs the project's sources and names any stale
  global ones. `--latest` syncs a global source only when the read works on that one source (named,
  or the source of a `show` answer); over many sources it syncs the project's alone.
- `--path` names one folder and turns the fallback off. `--global` and `--path` can't be used together.

## A whole docs site

```sh
docli inspect https://x.dev/docs/ --site      # the pages found and the split; writes nothing
docli add https://x.dev/docs/ --site          # every page under /docs/ as one source
docli add https://x.dev/ --site --under /guide/ --max-pages 300
```

For docs spread over many pages with no whole-docs file. Pages come from `/sitemap.xml`, or from
following links when there is none; only pages of that host under the path are taken, 100 at most
unless `--max-pages` says more. Folders mirror the URL paths, each file names its own page, and
links between pages point at the local files. A page that fails to load or to split is skipped
and listed; the rest is written. `docli sync` finds the pages again. Details: `docs/config.md`.

## Local folders

```sh
docli add docs --name project-docs            # every .md, .markdown and .mdx under docs/
docli add notes --ignore drafts --ignore '**/*.mdx'
docli show project-docs billing               # a small file whole, a big one as an outline
docli show project-docs billing.md/Refunds    # one section: only its lines
docli search refund window                    # local and web sources in one call
```

- **In place.** `.docli/<name>/` holds only the rules, docli's record and generated `INDEX.md`
  maps. The real files are the only copy, and docli never writes in your folder. Dot-folders,
  `node_modules` and symlinks are skipped.
- **Always current.** Every read hashes the folder first (no network), so an edit, a new file or
  a deleted file shows on the next command with no `sync`. `sync` and `check` only report what
  changed since the saved index.
- **Cheap.** A file up to `collapse_tokens` (1500) is one entry. A bigger file is split by its
  headings under the same rules as web sources; `show` gives the real file and the line range
  (`origin`, `lines`), and a search hit gives a `line` that matches `grep -n`.
- **Honest about age.** Every search hit carries `source_kind` (`local` or `web`) and
  `updated_at`: a local doc's last commit (or its file time when it has uncommitted edits), a web
  source's last sync.
- **Doc against code.** A doc can name the code it describes in its YAML header:

  ```yaml
  ---
  covers: [backend/billing/**, backend/api/invoices.go]
  ---
  ```

  When one of those paths has a git commit newer than the doc's last edit, reads of that doc and
  `docli check` add a `may_stale` note with the path that moved and both dates. docli reports it
  and never edits the doc. Paths are relative to the git root; `source.yaml` can hold the same
  list for docs without a header ([docs/config.md](docs/config.md)).
- `diff` and `changelog` do not apply: nothing is copied, so the history is in git.
- `docli list --files --json` adds the tokens of each real file, for context-budget tools.

## For agents

Every command takes `--json` and prints one fixed envelope:

```json
{
  "ok": true,
  "command": "search",
  "data": [
    {
      "source": "telegram-bot-api",
      "path": "available-methods/copyMessage.md",
      "title": "copyMessage",
      "kind": "method",
      "tokens": 982,
      "match": "content",
      "line": 18,
      "snippet": "…Unique identifier of the message effect to be added to the message…"
    }
  ],
  "stale": []
}
```

Errors have stable codes (`usage`, `empty`, `not_found`, `ambiguous`, `coverage`, `error`) and
exit 1. See [docs/json.md](docs/json.md) for every command's output.

A good read loop:

1. `docli tree --json` or read `.docli/<source>/INDEX.md`.
2. `docli show <name> --json`, or open the file directly.
3. If `stale` reports `stale`, run `docli sync <source>`, or repeat the read with `--latest`.
   If it reports `may_stale`, check that local doc against the code it covers.

`docli agents` adds a short docli block to the project's `AGENTS.md`, the file any coding agent
reads; a later run replaces only that block. For Claude Code, `docli skill` writes the fuller guide
as a skill (optional). Results of `list`, `show` and `search` carry `scope`: `project` or `global`.

## Tuning a source

If a site splits badly, preview the split with flags, save the rules, then sync:

```sh
docli inspect https://example.com/docs --selector main --drop .sidebar --file-level 3
docli inspect https://example.com/docs --selector main --drop .sidebar --file-level 3 --save
docli sync example-docs
```

The rules live in `.docli/<source>/source.yaml`; see [docs/config.md](docs/config.md).
Telegram's Bot API has a built-in preset (`--preset telegram-bot-api`), which also works on a
saved copy of the page.

## Development

```sh
make          # list targets
make test     # all tests (SHORT=1 skips the headless-browser test)
make lint     # gofmt check + go vet
make doctor   # check Go and the optional browser
make release VERSION=v0.2.0   # tag and push; GitHub Actions builds the release
```

## License

Not yet chosen.
