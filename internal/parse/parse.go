// Package parse turns a fetched source into an outline. Each source type is a
// Parser; adding a type means adding one Parser to the list below and nothing
// else (splitting, storage, sync and output work on outlines only).
package parse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/morethancoder/docli/internal/config"
	"github.com/morethancoder/docli/internal/fetch"
	"github.com/morethancoder/docli/internal/outline"
)

// Parser turns one kind of source into an outline.
type Parser interface {
	Name() string
	Detect(raw *fetch.Raw) bool
	Parse(raw *fetch.Raw, src *config.Source) (*outline.Document, error)
}

// Parsers is the registry, tried in order for format: auto.
var Parsers = []Parser{Markdown{}, HTML{}}

func byName(name string) Parser {
	for _, p := range Parsers {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// Result is a parsed source plus how it was obtained.
type Result struct {
	Doc      *outline.Document
	Raw      *fetch.Raw
	Parser   string
	Rendered bool   // loaded through the headless browser
	Note     string // why the browser was used, when it was
	// Site is set for a site source: the pages found and the ones left out.
	Site *SiteReport
}

// SiteReport says how the pages of a site source were found and which were
// left out.
type SiteReport struct {
	FoundBy string        `json:"found_by"` // "sitemap" or "links"
	Under   string        `json:"under"`    // the path prefix pages must have
	Found   int           `json:"found"`    // pages found under the prefix
	Pages   int           `json:"pages"`    // pages in the source
	Skipped []SkippedPage `json:"skipped"`
}

// SkippedPage is a page of a site that is not in the source.
type SkippedPage struct {
	URL string `json:"url"`
	// Why: "load" (it could not be fetched or parsed), "coverage" (its split
	// would lose or repeat text; --force writes it) or "empty" (no text of
	// its own: a list of links, or the page a site shows for a missing one).
	Why    string `json:"why"`
	Reason string `json:"reason"`
}

// Load fetches and parses a source by its rules.
func Load(ctx context.Context, src *config.Source) (*Result, error) {
	var raw *fetch.Raw
	var err error
	if src.Render == "browser" {
		raw, err = fetch.Browser(ctx, src.URL)
	} else {
		raw, err = fetch.Static(ctx, src.URL)
	}
	if err != nil {
		return nil, err
	}
	if err := softNotFound(raw, src); err != nil {
		return nil, err
	}
	res, err := parseRaw(raw, src)
	if src.Render != "auto" || (err == nil && !looksEmpty(res.Doc)) {
		return res, err
	}
	// auto: the static page had no real content, so JavaScript probably
	// builds it. Load it in the browser.
	braw, berr := fetch.Browser(ctx, src.URL)
	if berr != nil {
		if errors.Is(berr, fetch.ErrNoBrowser) && err == nil {
			res.Note = "static page looks empty and no browser was found; " + berr.Error()
			return res, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%v; browser fallback: %v", err, berr)
		}
		return nil, berr
	}
	bres, berr := parseRaw(braw, src)
	if berr != nil {
		return nil, berr
	}
	bres.Note = "static page had no real content; loaded with headless browser"
	return bres, nil
}

// ErrSoftNotFound means a URL named a text file (llms.txt, docs.md) but the
// server answered 200 with a web page: most sites do that for a missing file.
var ErrSoftNotFound = errors.New("not a text file")

// softNotFound refuses an HTML page served for a .md/.txt URL, unless the
// source's format was set by hand (--format html).
func softNotFound(raw *fetch.Raw, src *config.Source) error {
	if src.Format != "auto" || !textURL(raw.URL) {
		return nil
	}
	ct := strings.ToLower(raw.ContentType)
	head := bytes.ToLower(bytes.TrimSpace(firstBytes(raw.Body, 512)))
	if strings.Contains(ct, "html") || bytes.HasPrefix(head, []byte("<!doctype html")) || bytes.HasPrefix(head, []byte("<html")) {
		return fmt.Errorf("%w: %s answered with a web page (content-type %q), the page a site shows for a missing file; pass --format html to read it anyway", ErrSoftNotFound, raw.URL, raw.ContentType)
	}
	return nil
}

// textURL reports whether a URL's path names a markdown or text file.
func textURL(raw string) bool {
	p := strings.ToLower(raw)
	if u, err := url.Parse(raw); err == nil {
		p = strings.ToLower(u.Path)
	}
	for _, ext := range []string{".md", ".markdown", ".mdx", ".txt"} {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

func parseRaw(raw *fetch.Raw, src *config.Source) (*Result, error) {
	var p Parser
	if src.Format != "auto" {
		p = byName(src.Format)
	} else {
		for _, c := range Parsers {
			if c.Detect(raw) {
				p = c
				break
			}
		}
		if p == nil {
			p = HTML{}
		}
	}
	doc, err := p.Parse(raw, src)
	if err != nil {
		return nil, err
	}
	if doc.Title == "" {
		doc.Title = src.Name
	}
	return &Result{Doc: doc, Raw: raw, Parser: p.Name(), Rendered: raw.Rendered}, nil
}

// looksEmpty says a page has no real docs content: no headings and very
// little text (an app shell waiting for JavaScript).
func looksEmpty(d *outline.Document) bool {
	return len(d.Root.Children) == 0 && len(strings.TrimSpace(d.SourceText)) < 500
}
