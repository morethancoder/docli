package plan

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morethancoder/docli/internal/config"
	"github.com/morethancoder/docli/internal/parse"
)

// Regression tests for the gaps the agent field test found (docs/field-test.md).
// The fixtures are rendered pages saved with scripts and styles stripped.

func TestFieldFixturesCoverage(t *testing.T) {
	for _, f := range []string{"antd-home.html", "antd-toast.html", "datastar-attributes.html"} {
		t.Run(f, func(t *testing.T) {
			src := &config.Source{Name: "x", Render: "static"}
			src.Defaults()
			p, _ := load(t, f, src)
			if !p.Coverage.OK {
				t.Errorf("coverage: %+v", p.Coverage)
			}
		})
	}
}

func TestCodeHasNoLineNumbers(t *testing.T) {
	src := &config.Source{Name: "ds", Render: "static"}
	src.Defaults()
	p, _ := load(t, "datastar-attributes.html", src)
	var body string
	for _, f := range p.Files {
		if strings.HasSuffix(f.Path, "data-on-interval.md") {
			body = f.Body
		}
	}
	if !strings.Contains(body, "<div data-on-interval=\"$count++\"></div>") {
		t.Fatalf("example missing or numbered:\n%s", body)
	}
	if strings.Contains(body, "1<div") {
		t.Errorf("line numbers baked into code:\n%s", body)
	}
}

func TestTableWithLineBreakStaysATable(t *testing.T) {
	p, _ := telegram(t)
	f := byPath(p)["available-types/InlineKeyboardButton.md"]
	if f == nil {
		t.Fatal("no InlineKeyboardButton file")
	}
	if !strings.Contains(f.Body, "|callback_data|String|") {
		t.Errorf("type fields are not a table:\n%.600s", f.Body)
	}
}

func TestCoverageIgnoresMarkupEdges(t *testing.T) {
	cases := []struct {
		name, source, out string
	}{
		{"fence label", "Toast.config({ duration: 1000 })", "```ts\nToast.config({ duration: 1000 })\n```"},
		{"split at a link", "Made with love byXTech", "Made with love by[XTech](https://x.example)"},
		{"joined links", "Get Started Preview", "[Get Started](/a)[Preview](/b)"},
		{"br in a table cell", "May be empty. This offers", "|May be empty.<br />This offers|"},
		// Round 3: a numbered heading's number is dropped from its file title.
		{"numbered heading", "### 2. Add a query", "2. Add a query"},
		{"bold numbered heading", "## **6. Verify**", "6. Verify"},
		// Issue 2: the page text has the number mid-line, the markdown at a line start.
		{"bold step number", "Android setup 1. Add the SDK binaries to libs 2. Update build.gradle", "Android setup\n\n**1. Add the SDK binaries** to libs\n\n**2. Update build.gradle**"},
		// Issue 2: the converter's marker between two lists that touch.
		{"list end comment", "one two", "1. one\n\n<!--THE END-->\n\n1. two"},
		{"markdown escape", "one day is 24*60*60 seconds", "one day is 24\\*60\\*60 seconds"},
	}
	for _, c := range cases {
		if cov := checkCoverage(c.source, []string{c.out}, ""); !cov.OK {
			t.Errorf("%s: %+v", c.name, cov)
		}
	}
	// A number that is no list marker on either side is still counted.
	if cov := checkCoverage("wait 3 seconds", []string{"wait seconds"}, ""); cov.OK {
		t.Errorf("lost number not caught: %+v", cov)
	}
	// A real loss is still caught.
	if cov := checkCoverage("alpha beta gamma", []string{"alpha gamma"}, ""); cov.OK || cov.Missing != 1 {
		t.Errorf("lost word not caught: %+v", cov)
	}
}

// Issue 1: a cell that spans rows is written into every row it covers. Those
// copies are not duplicates, but a real duplicate next to them still fails.
func TestCoverageAllowsSpannedCells(t *testing.T) {
	const page = `<html><body><main><h1>Tasks</h1><p>` + "%s" + `</p><table>
<tr><th>Task</th><th>Mode</th></tr>
<tr><td rowspan="3">Reference-to-video</td><td>Subject</td></tr>
<tr><td>Motion</td></tr>
<tr><td>Style</td></tr>
</table></main></body></html>`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "span.html"), []byte(strings.Replace(page, "%s", strings.Repeat("Filler text so the page is not empty. ", 12), 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	src := &config.Source{Name: "x", Render: "static", URL: "file://" + filepath.Join(dir, "span.html")}
	src.Defaults()
	res, err := parse.Load(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	p := Build(res.Doc, src)
	if !p.Coverage.OK {
		t.Fatalf("spanned cell counted as duplicate: %+v", p.Coverage)
	}
	var body string
	for _, f := range p.Files {
		body += f.Body
	}
	if n := strings.Count(body, "Reference-to-video"); n != 3 {
		t.Fatalf("want the cell in all 3 rows, got %d:\n%s", n, body)
	}
	if cov := checkCoverage(res.Doc.SourceText, []string{body, "Tasks", "Motion"}, res.Doc.Repeated); cov.OK {
		t.Errorf("a real duplicate passed: %+v", cov)
	}
}

// The article's own <header> holds the page title and is kept; the site's
// header is chrome and goes. A heading's self-link ("¶") is not docs text.
func TestArticleHeaderKeptAndPermalinksDropped(t *testing.T) {
	const page = `<html><head><title>Install | Some Site</title></head><body>
<header><a href="/">Sitewide navigation bar words</a></header>
<main><article><header><h1>Installing the kit</h1></header>
<p>` + "%s" + `</p>
<h2 id="steps">Steps<a class="headerlink" href="#steps" title="Link to this heading">¶</a></h2>
<p>Run the installer and wait.</p>
<dl><dt id="x.run">run()<a class="headerlink" href="#x.run" title="Link to this definition">¶</a></dt><dd>Starts it.</dd></dl>
<h2 id="more" class="anchor">More<a class="hash-link" href="#more" title="Direct link to More">​</a></h2>
<p>Nothing else to say here.</p>
</article></main></body></html>`
	dir := t.TempDir()
	file := filepath.Join(dir, "p.html")
	if err := os.WriteFile(file, []byte(strings.Replace(page, "%s", strings.Repeat("Filler text so the page is not empty. ", 12), 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	src := &config.Source{Name: "x", Render: "static", URL: "file://" + file}
	src.Defaults()
	res, err := parse.Load(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	p := Build(res.Doc, src)
	if !p.Coverage.OK {
		t.Errorf("coverage: %+v", p.Coverage)
	}
	var all string
	for _, f := range p.Files {
		all += f.Title + "\n" + f.Body + "\n"
	}
	if !strings.Contains(all, "Installing the kit") {
		t.Errorf("the h1 inside the article's header is lost:\n%s", all)
	}
	for _, bad := range []string{"Sitewide navigation", "¶", "Link to this", "Direct link"} {
		if strings.Contains(all, bad) {
			t.Errorf("%q should not be in the docs:\n%s", bad, all)
		}
	}
}

// Apple's docs put <wbr> inside long symbol names: the page shows one word,
// so the source text must count one word too (issue #8).
func TestCoverageKeepsWbrWordsWhole(t *testing.T) {
	const page = `<html><body><main><h1>CAShapeLayer</h1><p>` + "%s" + `</p>
<p>Set <code>line<wbr>Dash<wbr>Pattern</code> and <a href="#x">Custom<wbr>String<wbr>Convertible</a>.</p>
<p>See <span>CAShape<wbr>Layer<wbr>Line<wbr>Cap</span>.</p></main></body></html>`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "wbr.html"), []byte(strings.Replace(page, "%s", strings.Repeat("Filler text so the page is not empty. ", 12), 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	src := &config.Source{Name: "x", Render: "static", URL: "file://" + filepath.Join(dir, "wbr.html")}
	src.Defaults()
	res, err := parse.Load(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if p := Build(res.Doc, src); !p.Coverage.OK {
		t.Fatalf("<wbr> split a word: %+v", p.Coverage)
	}
}

// A link right before other inline text ("<a>0.61.0</a><time>February")
// is split by "](url)" in markdown, so the source must split there too
// (issue #10). The converter writes a link without href as "[text]()" too.
func TestCoverageSplitsAtLinkEdges(t *testing.T) {
	const page = `<html><body><main><h1>Changelog</h1><p>` + "%s" + `</p>
<div style="display:flex"><a href="/docs/changelog/0.61.0"><span>0.61.0</span></a><time dateTime="2026-02-25">February 25, 2026</time></div>
<p>Read the<a href="/x">guide</a>now, or see Plain<a name="anchor">Anchor</a>Text.</p></main></body></html>`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cl.html"), []byte(strings.Replace(page, "%s", strings.Repeat("Filler text so the page is not empty. ", 12), 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	src := &config.Source{Name: "x", Render: "static", URL: "file://" + filepath.Join(dir, "cl.html")}
	src.Defaults()
	res, err := parse.Load(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if p := Build(res.Doc, src); !p.Coverage.OK {
		t.Fatalf("link edge split a word on one side only: %+v", p.Coverage)
	}
}
