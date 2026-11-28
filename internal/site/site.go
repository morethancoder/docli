// Package site reads a docs site that spreads its docs over many pages as
// one source: it finds the pages under a path prefix (from /sitemap.xml, or
// by following links), loads each one like a single-page source, and joins
// them into one outline whose folders mirror the URL paths.
package site

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/PuerkitoBio/goquery"

	"github.com/morethancoder/docli/internal/config"
	"github.com/morethancoder/docli/internal/fetch"
	"github.com/morethancoder/docli/internal/outline"
	"github.com/morethancoder/docli/internal/parse"
	"github.com/morethancoder/docli/internal/plan"
)

// Parallel is how many pages of a site are loaded at once.
const Parallel = 4

// minOwnText is the fewest letters outside links a page needs to count as
// docs. Under it the page is a list of links (a category page) or the page a
// site shows for a missing one.
const minOwnText = 150

// maxSitemaps caps the files read through a sitemap index.
const maxSitemaps = 50

// Page is one page of a site.
type Page struct {
	URL string
	Rel string // path below the prefix, no leading or trailing slash
	Res *parse.Result
	Err error         // it could not be loaded
	Cov plan.Coverage // of the page split by itself
	// Empty: the page has no text of its own.
	Empty bool
}

// Loaded is a site with its pages fetched and parsed.
type Loaded struct {
	Start   *url.URL
	Under   string // path prefix, "/docs/"
	FoundBy string // "sitemap" or "links"
	Pages   []*Page
	wanted  func(rel string) bool // the source's include and ignore patterns
}

// rel is a URL path below the prefix, without leading or trailing slash.
func (l *Loaded) rel(p string) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimRight(p, "/")+"/", l.Under), "/")
}

// TooManyError says a site has more pages under the prefix than allowed.
type TooManyError struct {
	Found, Max int
	More       bool // links were still turning up pages
	Under      string
}

func (e *TooManyError) Error() string {
	n := fmt.Sprint(e.Found)
	if e.More {
		n = "over " + fmt.Sprint(e.Max)
	}
	return fmt.Sprintf("found %s pages under %s, the limit is %d: raise it with --max-pages, or take a part of the site with --under <path>",
		n, e.Under, e.Max)
}

// Load finds the pages of a site source and loads them, Parallel at a time.
func Load(ctx context.Context, src *config.Source) (*Loaded, error) {
	start, err := url.Parse(src.URL)
	if err != nil {
		return nil, err
	}
	under := src.Site.Under
	if under == "" {
		under = start.Path
	}
	under = "/" + strings.Trim(under, "/")
	if under != "/" {
		under += "/"
	}
	l := &Loaded{Start: start, Under: under, wanted: src.Wanted}
	urls := l.fromSitemap(ctx)
	if len(urls) > 0 {
		l.FoundBy = "sitemap"
		if len(urls) > src.Site.MaxPages {
			return nil, &TooManyError{Found: len(urls), Max: src.Site.MaxPages, Under: under}
		}
		l.Pages = make([]*Page, len(urls))
		each(len(urls), func(i int) { l.Pages[i] = l.load(ctx, src, urls[i]) })
	} else {
		l.FoundBy = "links"
		if err := l.fromLinks(ctx, src); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(l.Pages, func(i, j int) bool { return l.Pages[i].Rel < l.Pages[j].Rel })
	return l, nil
}

// each runs fn(0..n-1), Parallel at a time.
func each(n int, fn func(i int)) {
	sem := make(chan struct{}, Parallel)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			fn(i)
		}()
	}
	wg.Wait()
}

// inScope reports whether a URL path is the prefix or below it.
func (l *Loaded) inScope(p string) bool {
	return strings.HasPrefix(strings.TrimRight(p, "/")+"/", l.Under)
}

// notPages are path endings that are files, not docs pages.
var notPages = map[string]bool{
	".xml": true, ".json": true, ".pdf": true, ".zip": true, ".gz": true, ".png": true, ".jpg": true, ".jpeg": true,
	".gif": true, ".svg": true, ".webp": true, ".ico": true, ".css": true, ".js": true, ".mp4": true, ".webm": true,
	".woff": true, ".woff2": true, ".rss": true, ".atom": true, ".yaml": true, ".yml": true,
}

// pageURL turns a link or sitemap entry into the address of a page of this
// site under the prefix: the site's own scheme and host, no query, no
// fragment. ok is false for anything else. sameHost false accepts any host
// (a sitemap written with a placeholder host).
func (l *Loaded) pageURL(raw string, base *url.URL, sameHost bool) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	if sameHost && !strings.EqualFold(u.Host, l.Start.Host) {
		return "", false
	}
	if !l.inScope(u.Path) || notPages[strings.ToLower(path.Ext(u.Path))] {
		return "", false
	}
	if rel := l.rel(u.Path); rel != "" && l.wanted != nil && !l.wanted(rel) {
		return "", false // left out by the source's include and ignore patterns
	}
	out := url.URL{Scheme: l.Start.Scheme, Host: l.Start.Host, Path: u.Path}
	return out.String(), true
}

// key makes "/docs/a" and "/docs/a/" one page.
func key(u string) string { return strings.TrimRight(u, "/") }

// fromSitemap lists the pages under the prefix that /sitemap.xml names, in
// path order. It returns nothing when the site has no sitemap (a site may
// answer 200 with its HTML shell) or none of its pages are under the prefix.
func (l *Loaded) fromSitemap(ctx context.Context) []string {
	origin := l.Start.Scheme + "://" + l.Start.Host
	queue := []string{origin + "/sitemap.xml"}
	seen := map[string]bool{}
	var pages []string
	for read := 0; len(queue) > 0 && read < maxSitemaps; read++ {
		next := queue[0]
		queue = queue[1:]
		raw, err := fetch.Static(ctx, next)
		if err != nil {
			continue
		}
		root, locs := sitemapLocs(raw.Body)
		for _, loc := range locs {
			switch root {
			case "sitemapindex":
				// A child sitemap is on this site, whatever host the index names.
				if u, err := url.Parse(loc); err == nil && u.Path != "" {
					queue = append(queue, origin+u.Path)
				}
			case "urlset":
				if p, ok := l.pageURL(loc, nil, false); ok && !seen[key(p)] {
					seen[key(p)] = true
					pages = append(pages, p)
				}
			}
		}
	}
	sort.Strings(pages)
	return pages
}

// sitemapLocs returns the root element of a sitemap file and its <loc>
// values. Anything that is not a sitemap gives no values.
func sitemapLocs(body []byte) (root string, locs []string) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err != nil {
			return root, locs
		}
		el, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if root == "" {
			root = el.Name.Local
			if root != "urlset" && root != "sitemapindex" {
				return "", nil
			}
			continue
		}
		if el.Name.Local == "loc" {
			var v string
			if dec.DecodeElement(&v, &el) == nil && strings.TrimSpace(v) != "" {
				locs = append(locs, strings.TrimSpace(v))
			}
		}
	}
}

// fromLinks loads the start page and follows links under the prefix, level
// by level, until no new page turns up.
func (l *Loaded) fromLinks(ctx context.Context, src *config.Source) error {
	first, ok := l.pageURL(l.Start.String(), nil, true)
	if !ok { // --under names another part of the site than the URL given
		first = l.Start.Scheme + "://" + l.Start.Host + l.Under
	}
	seen := map[string]bool{key(first): true}
	level := []string{first}
	for len(level) > 0 && ctx.Err() == nil {
		if len(l.Pages)+len(level) > src.Site.MaxPages {
			return &TooManyError{Found: len(l.Pages) + len(level), Max: src.Site.MaxPages, More: true, Under: l.Under}
		}
		pages := make([]*Page, len(level))
		each(len(level), func(i int) { pages[i] = l.load(ctx, src, level[i]) })
		l.Pages = append(l.Pages, pages...)
		level = nil
		for _, p := range pages {
			if p.Res == nil || p.Res.Raw == nil {
				continue
			}
			base, err := url.Parse(p.Res.Raw.URL)
			if err != nil {
				continue
			}
			doc, err := goquery.NewDocumentFromReader(bytes.NewReader(p.Res.Raw.Body))
			if err != nil {
				continue
			}
			doc.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
				if u, ok := l.pageURL(a.AttrOr("href", ""), base, true); ok && !seen[key(u)] {
					seen[key(u)] = true
					level = append(level, u)
				}
			})
		}
		sort.Strings(level)
	}
	return nil
}

// load fetches and parses one page with the source's rules.
func (l *Loaded) load(ctx context.Context, src *config.Source, pageURL string) *Page {
	p := &Page{URL: pageURL}
	if u, err := url.Parse(pageURL); err == nil {
		p.Rel = l.rel(u.Path)
	}
	ps := *src
	ps.URL, ps.Site, ps.Base = pageURL, nil, ""
	res, err := parse.Load(ctx, &ps)
	if err != nil {
		p.Err = err
		return p
	}
	// Sections are named by the page asked for, even if it redirected.
	res.Doc.URL = pageURL
	hoistTitle(res.Doc)
	p.Res = res
	p.Empty = ownText(res, &ps) < minOwnText
	if !p.Empty {
		p.Cov = plan.Build(res.Doc, &ps).Coverage
	}
	return p
}

// hoistTitle makes a page's only heading its title. The outline builder
// does that for a page with sub-headings; a short page with one heading and
// text would otherwise be a file named by its <title> with that heading
// repeated inside.
func hoistTitle(d *outline.Document) {
	r := d.Root
	if d.TitleInContent || len(r.Children) != 1 || len(r.Children[0].Children) > 0 || strings.TrimSpace(r.Body) != "" {
		return
	}
	top := r.Children[0]
	d.Title, d.TitleInContent = top.Title, true
	r.Body, r.Anchor, r.Children = top.Body, top.Anchor, nil
}

// siteSuffix finds the site name that every <title> ends with
// ("Install | Acme Docs"), so page titles can drop it.
func siteSuffix(titles []string) string {
	if len(titles) < 2 {
		return ""
	}
	for _, sep := range []string{" | ", " · ", " — ", " – ", " - "} {
		i := strings.LastIndex(titles[0], sep)
		if i <= 0 {
			continue
		}
		suffix := titles[0][i:]
		all := true
		for _, t := range titles {
			if !strings.HasSuffix(t, suffix) || len(t) == len(suffix) {
				all = false
				break
			}
		}
		if all {
			return suffix
		}
	}
	return ""
}

var mdLinkOrImage = regexp.MustCompile(`!?\[[^\]]*\]\([^)]*\)`)

// ownText counts the letters and digits of a page that are not link text.
func ownText(res *parse.Result, src *config.Source) int {
	count := func(s string) (n int) {
		for _, r := range s {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				n++
			}
		}
		return n
	}
	if res.Parser == "html" {
		if root, _, err := parse.ContentRoot(res.Raw, src); err == nil {
			return count(root.Text()) - count(root.Find("a").Text())
		}
	}
	n := 0
	outline.Walk(res.Doc.Root, func(x *outline.Node) { n += count(mdLinkOrImage.ReplaceAllString(x.Body, "")) })
	return n
}

// Text is the text of every page that loaded, for the source's fingerprint.
// It does not depend on which pages are written, so a check and a forced
// sync agree.
func (l *Loaded) Text() string {
	var sb strings.Builder
	for _, p := range l.Pages {
		if p.Res != nil {
			sb.WriteString(p.URL + "\n" + p.Res.Doc.SourceText + "\n")
		}
	}
	return sb.String()
}

// Document joins the pages into one outline. A page that did not load, has
// no text of its own, or fails the coverage check (unless force) is left out
// and listed in the report.
func (l *Loaded) Document(src *config.Source, force bool) (*parse.Result, error) {
	rep := &parse.SiteReport{FoundBy: l.FoundBy, Under: l.Under, Found: len(l.Pages), Skipped: []parse.SkippedPage{}}
	root := &outline.Node{Title: l.Start.Host + strings.TrimRight(l.Under, "/"), Synthetic: true}
	doc := &outline.Document{Title: root.Title, URL: src.URL, Root: root, Format: "html"}
	res := &parse.Result{Doc: doc, Raw: &fetch.Raw{URL: src.URL}, Site: rep}
	var text, repeated strings.Builder
	var fromTitleTag []string
	for _, p := range l.Pages {
		if p.Res != nil && !p.Res.Doc.TitleInContent {
			fromTitleTag = append(fromTitleTag, p.Res.Doc.Title)
		}
	}
	suffix := siteSuffix(fromTitleTag)
	for _, p := range l.Pages {
		switch {
		case p.Err != nil:
			rep.Skipped = append(rep.Skipped, parse.SkippedPage{URL: p.URL, Why: "load", Reason: p.Err.Error()})
			continue
		case p.Empty:
			rep.Skipped = append(rep.Skipped, parse.SkippedPage{URL: p.URL, Why: "empty",
				Reason: "no text of its own (a list of links, or a page that does not exist)"})
			continue
		case !p.Cov.OK && !force:
			rep.Skipped = append(rep.Skipped, parse.SkippedPage{URL: p.URL, Why: "coverage",
				Reason: fmt.Sprintf("coverage check failed: %d words missing, %d duplicated (%s); --force writes it",
					p.Cov.Missing, p.Cov.Duplicated, strings.Join(p.Cov.Examples, ", "))})
			continue
		}
		rep.Pages++
		d := p.Res.Doc
		if !d.TitleInContent {
			d.Title = strings.TrimSuffix(d.Title, suffix)
		}
		text.WriteString(d.SourceText + "\n")
		repeated.WriteString(d.Repeated + "\n")
		res.Parser = p.Res.Parser
		res.Rendered = res.Rendered || p.Res.Rendered
		n := root
		if p.Rel == "" { // the page at the prefix itself is the source's own text
			doc.Title, doc.TitleInContent = d.Title, d.TitleInContent
			root.Title, root.Synthetic = d.Title, false
		} else {
			for _, seg := range strings.Split(p.Rel, "/") {
				n = child(n, slug(seg))
			}
			n.Title, n.Synthetic = d.Title, !d.TitleInContent
		}
		n.URL, n.Body = p.URL, d.Root.Body
		for _, c := range d.Root.Children {
			c.Parent = n
		}
		n.Children = append(d.Root.Children, n.Children...)
	}
	if rep.Pages == 0 {
		why := "no page found"
		if len(rep.Skipped) > 0 {
			why = fmt.Sprintf("%s: %s", rep.Skipped[0].URL, rep.Skipped[0].Reason)
		}
		return nil, fmt.Errorf("no page under %s%s could be added (%d found; first: %s)", l.Start.Host, l.Under, len(l.Pages), why)
	}
	doc.SourceText, doc.Repeated = text.String(), repeated.String()
	return res, nil
}

// child returns the node for a path segment under n, making a folder node
// for it when there is none. A node that holds pages is always a folder.
func child(n *outline.Node, seg string) *outline.Node {
	n.Group = true
	for _, c := range n.Children {
		if c.Slug == seg {
			return c
		}
	}
	c := &outline.Node{Title: seg, Slug: seg, Level: 1, Synthetic: true, Parent: n}
	n.Children = append(n.Children, c)
	return c
}

// slug makes a URL path segment a safe file name.
func slug(seg string) string {
	if s, err := url.PathUnescape(seg); err == nil {
		seg = s
	}
	var b strings.Builder
	for _, r := range strings.ToLower(seg) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if s := strings.Trim(b.String(), "-."); s != "" {
		return s
	}
	return "page"
}
