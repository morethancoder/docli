# Source rules (source.yaml)

Each source keeps its rules in `.docli/<name>/source.yaml`. `docli add` writes them, and every
later `sync` and stale check reuses them. Change them in one of these ways:

1. Preview with flags: `docli inspect <url|file|name> --file-level 3 --drop .sidebar`
   shows the tree, the sizes and the coverage without writing anything.
2. Save the rules you like: add `--save` to `inspect`, or edit `source.yaml` by hand.
3. Apply them: `docli sync <name>`.

## Fields

| field | default | meaning |
|---|---|---|
| `name` | from the URL (a local file: its file name, or its folder for `index`/`README`) | folder under `.docli/`. Letters, digits, dashes. |
| `url` | | `http(s)://` page or `file://` path. |
| `format` | `auto` | `auto`, `html` or `markdown`. `auto` decides from the content type and the text; a `.md` or `.txt` URL that answers with a web page is refused as a missing file, and `html` reads it anyway. |
| `render` | `auto` | `static` fetches the HTML. `browser` loads the page in headless Chrome, for docs built by JavaScript. `auto` tries static first and switches to the browser when the page has no real content. |
| `selector` | | CSS selector of the content area (HTML). Without it, docli takes `main`/`article`, or the smallest block that holds nearly all the headings. |
| `drop` | | CSS selectors removed before parsing (menus, footers, banners). |
| `file_level` | `0` | heading level written as one file each, e.g. `4` puts each `####` in its own file and makes shallower headings folders. `0` decides by size. |
| `collapse_tokens` | `1500` | with `file_level: 0`, a section whose whole subtree is under this size stays one file. |
| `max_tokens` | `6000` | a file over this size is split at its next heading level. |
| `kinds` | | labels for sections: a list of `{kind, title, under}`. `title` and `under` are regular expressions for the section title and its parent's title. The first match wins; unmatched sections are `section`. |
| `base` | | the real address of a saved page (`file://` copy), so links resolve to the site instead of the local file. Presets set it. |
| `changelog` | | title of the section whose children are dated entries; `docli changelog` reads them. |
| `check_every` | `24h` | how old the last stale check may be before a read starts a new one (Go duration). |

## Site sources

`docli add <url> --site` writes a `site` block: the source is every docs page of the site under one
path prefix, not one page.

| Field | Default | Meaning |
|---|---|---|
| `site.under` | the path of `url` | path prefix a page must have, e.g. `/docs/` (`--under`). Only pages of the same host count. |
| `site.max_pages` | `100` | an add or sync that finds more pages stops before writing (`--max-pages`). |

- Pages come from `/sitemap.xml` (index files too; an entry written with another host, such as a
  generator's placeholder, is read from the real host). With no sitemap, or none of its pages under the
  prefix, docli follows links under the prefix, starting at `url`.
- Folders mirror the URL path below the prefix. Each page is split by the rules above; `selector`, `drop`
  and `render` apply to every page. At most 4 pages load at once.
- A page is left out, and listed in the result, when it does not load, when its split fails the coverage
  check (`--force` writes it), or when it has under 150 letters of text outside links (a category page of
  links, or the page a site shows for a missing address).
- Trap: a sync fails, and writes nothing, when a page the source already holds does not load, because
  writing would delete that page's files over what is usually a network error. `--force` writes without it.
- Trap: the stale check of a site source fetches every page, so a read never runs it inside its budget;
  it goes straight to the background `docli check`.
- A versioned site lists old versions under the same prefix (`/docs/1.x/…`): narrow with `--under`, or
  raise `--max-pages`.

## Folder sources

`docli add <folder>` writes a `source.yaml` with `dir` instead of `url`. These fields apply:

| field | default | meaning |
|---|---|---|
| `dir` | | the folder, relative to the project root (the folder that holds `.docli`), or absolute. Outside the project and in the global store it is absolute. |
| `include` | | glob patterns; when set, only matching files are indexed. For a site source: matched against a page's URL path below the prefix. |
| `ignore` | | glob patterns of files and folders to skip. For a site source: URL paths to leave out, e.g. `1.x/**` for an old version of the docs. |
| `covers` | | a map from a doc glob to the code paths those docs describe, for docs with no `covers:` header. |
| `collapse_tokens` | `1500` | a file up to this size is one entry, read whole. |
| `max_tokens`, `file_level`, `kinds` | as above | how a bigger file is split into sections by its headings. |

Patterns match paths inside the folder, with `/` separators: `*` and `?` stay inside one name, `**`
spans folders, and a pattern with no slash matches a file or folder name at any depth (`drafts`,
`*.mdx`). Dot-folders, `node_modules` and symlinks are always skipped.

```yaml
name: project-docs
dir: docs
ignore: [drafts, '**/*.mdx']
collapse_tokens: 1500
max_tokens: 6000
covers:
  billing.md: [backend/billing/**]
  'api/**': [backend/api]
```

A doc's own header wins over the map:

```yaml
---
covers: [backend/billing/**, backend/api/invoices.go]
---
```

`covers` paths are relative to the git root. A plain path names a file or a whole folder; one with
`*`, `?` or `[` is a git glob (`**` spans folders). A doc is reported `may_stale` when a covered
path has a commit newer than the doc's last edit. Outside git there is no check.

A change to these rules takes effect on the next read; no sync is needed.

## Example: Telegram Bot API (the built-in preset)

```yaml
name: telegram-bot-api
url: https://core.telegram.org/bots/api
format: html
render: static
selector: '#dev_page_content'
file_level: 4
collapse_tokens: 1500
max_tokens: 6000
kinds:
  - kind: changelog-entry
    under: ^Recent changes$
  - kind: type
    title: ^[A-Z][A-Za-z0-9]+$
  - kind: method
    title: ^[a-z][A-Za-z0-9]+$
  - kind: guide
base: https://core.telegram.org/bots/api
changelog: Recent changes
check_every: 24h
```

Use a preset on a local copy with `docli add page.html --preset telegram-bot-api`.

## Safety

`add` and `sync` refuse to write a split that loses or duplicates text (the `coverage` check);
the error lists example words. Fix the rules (usually `selector` or `drop`) and try again, or
pass `--force` to write anyway.
