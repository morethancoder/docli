package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morethancoder/docli/internal/fetch"
	"github.com/morethancoder/docli/internal/store"
)

// siteServer serves a small docs site: pages by path, and a sitemap that
// names them with a placeholder host (as a Docusaurus site with no `url`
// set does). Tests change the pages between commands.
type siteServer struct {
	mu      sync.Mutex
	pages   map[string]string // path -> HTML body content
	broken  map[string]bool   // paths that answer 404
	sitemap bool
	hits    int
}

const filler = "This paragraph is here so the page has text of its own and is not taken for a list of links. " +
	"It says nothing useful, at some length, about the subject of the page it is on, and then it goes on " +
	"for one more sentence so that it is clearly over the smallest size a real page may have. "

func page(title, body string) string {
	return "<html><head><title>" + title + " | Site</title></head><body><main><h1>" + title + "</h1><p>" + filler + "</p>" + body + "</main></body></html>"
}

func (s *siteServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hits++
	if r.URL.Path == "/sitemap.xml" {
		if !s.sitemap {
			http.NotFound(w, r)
			return
		}
		paths := make([]string, 0, len(s.pages))
		for p := range s.pages {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
		for _, p := range paths {
			fmt.Fprintf(w, "<url><loc>https://your-docusaurus-site.example.com%s</loc></url>", p)
		}
		fmt.Fprint(w, "</urlset>")
		return
	}
	body, ok := s.pages[strings.TrimRight(r.URL.Path, "/")]
	if !ok || s.broken[strings.TrimRight(r.URL.Path, "/")] {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, body)
}

func newSite(t *testing.T, sitemap bool) (*env, *siteServer, string) {
	t.Helper()
	old := fetch.RetryDelay
	fetch.RetryDelay = time.Millisecond
	t.Cleanup(func() { fetch.RetryDelay = old })
	s := &siteServer{sitemap: sitemap, broken: map[string]bool{}, pages: map[string]string{
		"/docs/intro":       page("Intro", `<h2 id="start">Start</h2><p>See the <a href="/docs/sdk/android#install">Android install</a> and the <a href="/docs/sdk">SDK</a>.</p>`),
		"/docs/sdk":         page("SDK", `<p>Pick a platform.</p>`),
		"/docs/sdk/android": page("Android", `<h2 id="install">Install</h2><p>Add the library to the build file.</p>`),
		"/docs/category/x":  `<html><body><main><h1>Category</h1><a href="/docs/intro">Intro</a> <a href="/docs/sdk">SDK</a></main></body></html>`,
		"/docs/bad":         page("Bad", `<textarea>this text is lost by the converter</textarea>`),
		"/docs/gone":        page("Gone", ""),
		"/blog/post":        page("Post", ""),
	}}
	s.broken["/docs/gone"] = true
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	e := newEnv(t)
	return e, s, srv.URL
}

func siteOf(t *testing.T, raw map[string]any) (map[string]any, map[string]string) {
	t.Helper()
	rep, _ := data(raw)["site"].(map[string]any)
	if rep == nil {
		t.Fatalf("no data.site: %v", raw)
	}
	why := map[string]string{}
	for _, x := range rep["skipped"].([]any) {
		m := x.(map[string]any)
		u := m["url"].(string)
		why[u[strings.Index(u, "/docs"):]] = m["why"].(string)
	}
	return rep, why
}

// Issue 3: one source for a multi-page site, pages from a sitemap that uses
// a placeholder host. Folders mirror the URL paths, each file names its own
// page, links between pages are local, and pages that cannot be added are
// skipped and listed.
func TestSiteFromSitemap(t *testing.T) {
	e, _, base := newSite(t, true)
	code, env, raw := e.envelope("add", base+"/docs/", "--site", "--name", "site", "--render", "static")
	if code != 0 || !env.OK {
		t.Fatalf("add --site failed: %v", raw)
	}
	rep, why := siteOf(t, raw)
	if rep["found_by"] != "sitemap" || rep["pages"].(float64) != 3 || rep["found"].(float64) != 6 {
		t.Errorf("site report: %v", rep)
	}
	want := map[string]string{"/docs/bad": "coverage", "/docs/category/x": "empty", "/docs/gone": "load"}
	if fmt.Sprint(why) != fmt.Sprint(want) {
		t.Errorf("skipped: got %v, want %v", why, want)
	}
	dir := filepath.Join(e.root, "site")
	for _, f := range []string{"INDEX.md", "intro.md", "sdk/INDEX.md", "sdk/_overview.md", "sdk/android.md"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	for _, f := range []string{"bad.md", "gone.md", "category", "post.md", "blog"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s should not be written", f)
		}
	}
	intro, _ := os.ReadFile(filepath.Join(dir, "intro.md"))
	if !strings.Contains(string(intro), "source: "+base+"/docs/intro\n") {
		t.Errorf("intro.md does not name its own page:\n%s", intro)
	}
	if !strings.Contains(string(intro), "(sdk/android.md)") || !strings.Contains(string(intro), "(sdk/INDEX.md)") {
		t.Errorf("links between pages are not local:\n%s", intro)
	}
	if src, _ := os.ReadFile(filepath.Join(dir, "source.yaml")); !strings.Contains(string(src), "site:") || !strings.Contains(string(src), "max_pages: 100") {
		t.Errorf("site rules not saved:\n%s", src)
	}
	// --force writes the page that fails the coverage check too.
	code, _, raw = e.envelope("add", base+"/docs/", "--site", "--name", "site", "--render", "static", "--force")
	if rep, why := siteOf(t, raw); code != 0 || rep["pages"].(float64) != 4 || why["/docs/bad"] != "" {
		t.Errorf("--force: code %d, report %v", code, rep)
	}
}

// With no sitemap, pages come from following links under the prefix. The
// page at the prefix itself gives the source its title and overview.
func TestSiteFromLinks(t *testing.T) {
	e, s, base := newSite(t, false)
	s.pages = map[string]string{
		"/docs":   page("Docs home", `<a href="/docs/a">A</a> <a href="/other">Other</a> <a href="https://elsewhere.example/docs/z">Z</a>`),
		"/docs/a": page("A", `<a href="/docs/b/">B</a> <a href="/docs/a#top">top</a> <a href="/docs/logo.png">logo</a>`),
		"/docs/b": page("B", `<a href="/docs">home</a>`),
		"/other":  page("Other", ""),
	}
	code, _, raw := e.envelope("inspect", base+"/docs", "--site", "--name", "site", "--render", "static")
	rep, why := siteOf(t, raw)
	if code != 0 || rep["found_by"] != "links" || rep["pages"].(float64) != 3 || len(why) != 0 {
		t.Fatalf("inspect --site: code %d, report %v, skipped %v", code, rep, why)
	}
	if data(raw)["title"] != "Docs home" {
		t.Errorf("title: %v", data(raw)["title"])
	}
	if _, err := os.Stat(filepath.Join(e.root, "site")); err == nil {
		t.Error("inspect wrote the source")
	}
}

// More pages than the limit stops before any write and names the flag.
func TestSiteMaxPages(t *testing.T) {
	for _, sitemap := range []bool{true, false} {
		e, s, base := newSite(t, sitemap)
		if !sitemap {
			s.pages["/docs"] = page("Home", `<a href="/docs/intro">i</a> <a href="/docs/sdk">s</a> <a href="/docs/sdk/android">a</a>`)
		}
		code, env, raw := e.envelope("add", base+"/docs/", "--site", "--name", "site", "--render", "static", "--max-pages", "2")
		if code == 0 || env.OK || !strings.Contains(fmt.Sprint(raw["error"]), "--max-pages") {
			t.Errorf("sitemap=%v: code %d, %v", sitemap, code, raw)
		}
		if _, err := os.Stat(filepath.Join(e.root, "site")); err == nil {
			t.Errorf("sitemap=%v: the source was written", sitemap)
		}
	}
}

// A sync finds the pages again: a new page is added, a page that is gone
// from the site is removed. A page that fails to load stops the sync, so a
// network error does not delete its files.
func TestSiteSync(t *testing.T) {
	e, s, base := newSite(t, true)
	if code, _, raw := e.envelope("add", base+"/docs/", "--site", "--name", "site", "--render", "static"); code != 0 {
		t.Fatalf("add: %v", raw)
	}
	s.mu.Lock()
	delete(s.pages, "/docs/intro")
	s.pages["/docs/sdk/ios"] = page("iOS", "<p>Add the package.</p>")
	s.mu.Unlock()
	code, _, raw := e.envelope("sync", "site")
	if code != 0 {
		t.Fatalf("sync: %v", raw)
	}
	d := raw["data"].([]any)[0].(map[string]any)
	if fmt.Sprint(d["added"]) != "[sdk/ios.md]" || fmt.Sprint(d["removed"]) != "[intro.md]" {
		t.Errorf("sync: added %v, removed %v", d["added"], d["removed"])
	}
	s.mu.Lock()
	s.broken["/docs/sdk/android"] = true
	s.mu.Unlock()
	code, _, raw = e.envelope("sync", "site")
	if code == 0 || !strings.Contains(fmt.Sprint(raw["error"]), "did not load") {
		t.Errorf("sync with a broken page: code %d, %v", code, raw)
	}
	if _, err := os.Stat(filepath.Join(e.root, "site", "sdk", "android.md")); err != nil {
		t.Errorf("the broken page's file was removed: %v", err)
	}
}

// A site source's stale check is many requests, so a read never runs it
// inside its budget: it goes to the background check.
func TestSiteCheckRunsInBackground(t *testing.T) {
	e, s, base := newSite(t, true)
	if code, _, raw := e.envelope("add", base+"/docs/", "--site", "--name", "site", "--render", "static"); code != 0 {
		t.Fatalf("add: %v", raw)
	}
	if err := store.Open(e.root).SaveState("site", &store.State{}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	before := s.hits
	s.mu.Unlock()
	code, env, raw := e.envelope("search", "library")
	if code != 0 || len(raw["data"].([]any)) == 0 {
		t.Fatalf("search: %v", raw)
	}
	s.mu.Lock()
	after := s.hits
	s.mu.Unlock()
	if after != before {
		t.Errorf("the read fetched the site %d times", after-before)
	}
	if len(e.spawned) != 1 || !slices.Contains(e.spawned[0], "site") {
		t.Errorf("no background check started: %v", e.spawned)
	}
	if len(env.Stale) != 1 || env.Stale[0].Status != "pending" {
		t.Errorf("stale note: %+v", env.Stale)
	}
}

// --ignore on a site source leaves pages out by their path under the prefix
// (an old version of the docs), and the rule is saved for later syncs.
func TestSiteIgnoresPaths(t *testing.T) {
	e, _, base := newSite(t, true)
	hits := func(word string) int {
		_, _, raw := e.envelope("search", word, "--no-check")
		return len(raw["data"].([]any))
	}
	code, _, raw := e.envelope("add", base+"/docs/", "--site", "--name", "kit", "--render", "static", "--ignore", "sdk/**", "--ignore", "bad")
	if code != 0 {
		t.Fatalf("add: %v", raw)
	}
	if hits("library") != 0 {
		t.Error("the ignored page is still stored")
	}
	if hits("Intro") == 0 {
		t.Error("a page outside the ignore pattern is missing")
	}
	b, err := os.ReadFile(filepath.Join(e.root, "kit", "source.yaml"))
	if err != nil || !strings.Contains(string(b), "sdk/**") {
		t.Errorf("the ignore pattern is not saved: %s (%v)", b, err)
	}
	if code, _, raw := e.envelope("sync", "kit"); code != 0 {
		t.Fatalf("sync: %v", raw)
	}
	if hits("library") != 0 {
		t.Error("a sync brought the ignored page back")
	}
}
