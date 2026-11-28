# Next: one source for a multi-page docs site (GitHub issue #3)

Written 2026-11-28 and built the same day against the criteria below (`internal/site`, tests in
`internal/cli/site_test.go`). Three things differ from the criteria as written; see the end.

## Why

A docs site with no whole-docs file (`/llms-full.txt`) spreads its docs over many pages. Today that is one
`docli add` per page: the Docusaurus site in issue #3 took 32 adds, gave 32 sources and no shared INDEX.

## Interview answers (2026-11-28)

- Find pages from `/sitemap.xml` first; with no usable sitemap, follow links.
- Switched on by a flag (`--site`); pages under the given URL's path; plain `add` stays one page.
- At most 100 pages by default; `--max-pages` raises it.
- A page that cannot be added is skipped with a warning; the rest is written.
- Folders mirror the URL path.

## Acceptance criteria

1. `docli add <url> --site` makes ONE source from every docs page whose path starts with the path of `<url>`.
   `--under <path>` sets another path prefix (e.g. `--under /docs/`). Plain `add` (no flag) still reads one page.
2. Pages come from `/sitemap.xml` (sitemap index files included). A sitemap entry whose host is not the site's
   (a placeholder such as `your-docusaurus-site.example.com`) is read with the real host.
3. With no sitemap, or none of its pages under the prefix, docli follows same-host links under the prefix,
   starting at `<url>`, page by page, until no new page turns up.
4. More pages than the limit (100, or `--max-pages N`) stops before any write, with an error that names the
   number found and the flag.
5. The source has one top INDEX. Folders mirror the URL path below the prefix
   (`/docs/mobile-sdk/flutter-implementation` is `mobile-sdk/flutter-implementation/`). Each page is split by the
   token rules of today: a small page is one file, a bigger one a folder of sections.
6. Every file's `source` header is its own page URL (with the section anchor). A link from one page of the
   site to another points at the local file.
7. A page that fails to load, or whose split fails the coverage check, is skipped: the other pages are written,
   exit code 0, and the result lists each skipped page with its reason (human output and `--json`).
   `--force` writes pages that fail coverage too. If no page can be added, the command fails and writes nothing.
8. A page with no real content (a list of links only, or the app shell a site returns for a missing page) is
   skipped and listed the same way.
9. `docli inspect <url> --site` shows the pages found, how they were found (sitemap or links), files, tokens
   and skipped pages, and writes nothing.
10. The rules (`site` on, prefix, page limit) are saved in `source.yaml`; `docli sync <name>` finds the pages
    again, writes only changed files, and adds or removes files for pages that appeared or went away, with the
    version record of today.
11. A stale check of a site source never runs inside the 1.5 s read budget: it runs in the background
    `docli check`, compares all pages with the last sync and never writes doc files. `--latest` checks, syncs,
    then answers.
12. docli loads at most 4 pages of a site at once.
13. `--json` output of `add`, `inspect`, `sync` and `list` for a site source is described in `docs/json.md`;
    `docs/config.md`, the README, the skill text and the `Sources:` rule in `CLAUDE.md` name site sources.
14. Tests (served by httptest, no network): a site with a sitemap that uses a placeholder host; a site with no
    sitemap; a page that fails; the page limit; a sync after a page was added and one removed.
    Live proof: `docli add https://developers-gate.qi.iq/docs/ --site` (or the prefix that works there) gives one
    source with the site's docs pages and a passing `docli search` over it.

## What stays out

- No crawl outside the prefix or to other hosts, no login, no scheduled re-crawl (checks stay as they are).
- No automatic `--site`: docli never turns one page into a site without being told.

## Built differently from the criteria

- Criterion 7 on a sync: when a page the source already holds does not load, the sync fails and writes
  nothing (`--force` writes without it). Skipping it would delete that page's files over what is usually a
  network error. A page that never loaded (a dead sitemap entry) is skipped as the criterion says.
- Criterion 13: `docli list` got no new fields; a site source is listed as a web source with its start URL.
- Criterion 14's live proof: `docli add https://developers-gate.qi.iq/docs/ --site` gave one source, 52 of
  68 pages, 218 files, 86k tokens, coverage ok; the 16 skipped pages are category link lists and two
  Postman pages with no text of their own. The 68 include the old `1.x` version of the docs.
