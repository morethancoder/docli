package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/morethancoder/docli/internal/config"
)

func writeDoc(t *testing.T, root, rel, text string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func section(title string, words int) string {
	return "## " + title + "\n\n" + strings.Repeat(title+" words fill this section. ", words) + "\n\n"
}

// folderFixture is a folder with every shape of file the indexer must split
// without losing a line.
func folderFixture(t *testing.T) (project, docs string) {
	t.Helper()
	project = t.TempDir()
	docs = filepath.Join(project, "docs")
	big, err := os.ReadFile(filepath.Join("..", "..", "testdata", "llms.md"))
	if err != nil {
		t.Fatal(err)
	}
	writeDoc(t, docs, "llms.md", string(big))
	writeDoc(t, docs, "small.md", "# Small\n\nA short note.\n")
	writeDoc(t, docs, "front.md", "---\ntitle: Front matter doc\ncovers: [code/**]\n---\n\n# Front\n\nIntro text.\n\n"+
		section("Alpha", 150)+section("Beta", 150)+"### Deep\n\nDeep text.\n\n"+section("Gamma", 150))
	writeDoc(t, docs, "no-newline.md", "# Top\n\n"+section("One", 200)+section("Two", 200)+"last line without newline")
	writeDoc(t, docs, "crlf.md", strings.ReplaceAll("# Windows\n\n"+section("First", 200)+section("Second", 200), "\n", "\r\n"))
	writeDoc(t, docs, "setext.md", "Title\n=====\n\nIntro.\n\nPart one\n--------\n\n"+strings.Repeat("Setext body text here. ", 200)+
		"\n\nPart two\n--------\n\n"+strings.Repeat("More setext body. ", 200)+"\n")
	writeDoc(t, docs, "blank-lead.md", "\n\n\n"+section("Only", 200)+section("Other", 200))
	writeDoc(t, docs, "heading-only.md", "# Lonely\n\n## A\n\n"+strings.Repeat("a text. ", 800)+"\n## B\n\n### B1\n\n"+
		strings.Repeat("b1 text. ", 900)+"\n### B2\n\n"+strings.Repeat("b2 text. ", 900)+"\n")
	writeDoc(t, docs, "empty.md", "")
	writeDoc(t, docs, "plain.md", strings.Repeat("No headings at all in this file. ", 400))
	writeDoc(t, docs, "sub/deep/note.md", "# Note\n\nNested.\n")
	writeDoc(t, docs, "sub/INDEX.md", "# A real file called INDEX\n\nNot docli's.\n")
	writeDoc(t, docs, ".hidden/skip.md", "# Hidden\n")
	writeDoc(t, docs, "node_modules/pkg/readme.md", "# Dep\n")
	writeDoc(t, docs, "notes.txt", "not markdown")
	if err := os.Symlink(filepath.Join(docs, "small.md"), filepath.Join(docs, "link.md")); err != nil {
		t.Fatal(err)
	}
	return project, docs
}

func folderSource(name string) *config.Source {
	src := &config.Source{Name: name, Dir: "docs"}
	src.Defaults()
	return src
}

func TestFolderSectionsRebuildEveryFile(t *testing.T) {
	project, docs := folderFixture(t)
	st := Open(filepath.Join(project, ".docli"))
	src := folderSource("pd")
	if err := st.SaveConfig(src); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Reindex(src); err != nil {
		t.Fatal(err)
	}
	m, err := st.Manifest("pd")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"blank-lead.md", "crlf.md", "empty.md", "front.md", "heading-only.md", "llms.md", "no-newline.md",
		"plain.md", "setext.md", "small.md", "sub/INDEX.md", "sub/deep/note.md"}
	var got []string
	for o := range m.Origins {
		got = append(got, o)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("files indexed:\n got %v\nwant %v", got, want)
	}
	split := 0
	for origin, o := range m.Origins {
		type part struct {
			path     string
			from, to int
		}
		var parts []part
		for p, f := range m.Files {
			if f.Origin == origin && !f.Index {
				parts = append(parts, part{p, f.From, f.To})
			}
		}
		sort.Slice(parts, func(i, j int) bool { return parts[i].from < parts[j].from })
		if len(parts) > 1 {
			split++
		}
		real, _ := os.ReadFile(filepath.Join(docs, filepath.FromSlash(origin)))
		var joined bytes.Buffer
		next := 1
		for _, p := range parts {
			if p.from != next {
				t.Errorf("%s: %s starts at line %d, want %d (a gap or an overlap)", origin, p.path, p.from, next)
			}
			next = p.to + 1
			_, _, text, ok := st.Local("pd", p.path)
			if !ok {
				t.Fatalf("%s: no local text", p.path)
			}
			joined.Write(text)
		}
		if !bytes.Equal(joined.Bytes(), real) {
			t.Errorf("%s: %d sections joined differ from the file (%d vs %d bytes)", origin, len(parts), joined.Len(), len(real))
		}
		if len(real) > 0 && next-1 != o.Lines {
			t.Errorf("%s: sections end at line %d, the file has %d", origin, next-1, o.Lines)
		}
	}
	if split < 6 {
		t.Errorf("only %d files were split into sections; the fixture has at least 6 big ones", split)
	}
	// Small files stay whole; a big file with no headings stays whole with a warning.
	if f := m.Files["small.md"]; f == nil || f.Kind != "doc" || f.From != 1 {
		t.Errorf("small.md should be one entry: %+v", f)
	}
	if f := m.Files["plain.md"]; f == nil || f.Kind != "doc" {
		t.Errorf("plain.md has no headings and should be one entry: %+v", f)
	}
	// A real file named INDEX.md does not collide with docli's map of that folder.
	if f := m.Files["sub/INDEX.md"]; f == nil || !f.Index {
		t.Errorf("sub/INDEX.md should be docli's map: %+v", f)
	}
	if f := m.Files["sub/INDEX-2.md"]; f == nil || f.Origin != "sub/INDEX.md" {
		t.Errorf("the real sub/INDEX.md should be entry sub/INDEX-2.md: %+v", f)
	}
}

func TestFolderKeepsNoCopies(t *testing.T) {
	project, docs := folderFixture(t)
	st := Open(filepath.Join(project, ".docli"))
	src := folderSource("pd")
	if err := st.SaveConfig(src); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, docs)
	if _, _, err := st.Reindex(src); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(t, docs); after != before {
		t.Error("indexing changed the source folder")
	}
	err := filepath.WalkDir(st.Dir("pd"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(st.Dir("pd"), p)
		if rel == "source.yaml" || strings.HasPrefix(rel, ".meta"+string(filepath.Separator)) || filepath.Base(rel) == "INDEX.md" {
			return nil
		}
		t.Errorf("unexpected file in the store: %s", rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The maps hold summaries and line ranges, never the doc text.
	data, _ := os.ReadFile(filepath.Join(st.Dir("pd"), "front.md", "INDEX.md"))
	if !strings.Contains(string(data), "lines ") || strings.Contains(string(data), "Alpha words fill this section. Alpha words fill this section. Alpha words") {
		t.Errorf("front.md/INDEX.md should list sections with line ranges and no body text:\n%s", data)
	}
}

func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var sb strings.Builder
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, _ := d.Info()
		sb.WriteString(p + "|" + info.ModTime().String() + "|" + info.Mode().String() + "\n")
		return nil
	})
	return sb.String()
}

func TestFolderFindAndReadThroughStore(t *testing.T) {
	project, _ := folderFixture(t)
	st := Open(filepath.Join(project, ".docli"))
	src := folderSource("pd")
	if err := st.SaveConfig(src); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Reindex(src); err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]string{
		"small":          "small.md",
		"small.md":       "small.md",
		"front.md":       "front.md/INDEX.md",
		"front":          "front.md/INDEX.md",
		"front.md/Alpha": "front.md/Alpha.md",
		"front/Alpha":    "front.md/Alpha.md",
		"Gamma":          "front.md/Gamma.md",
		"sub/deep/note":  "sub/deep/note.md",
	} {
		h, err := st.Find(ref, "pd")
		if err != nil || h.Path != want {
			t.Errorf("Find(%q) = %q, %v; want %q", ref, h.Path, err, want)
		}
	}
	// The tree, show and browse all read through ReadFile + SplitFile.
	data, err := st.ReadFile("pd", "front.md/Alpha.md")
	if err != nil {
		t.Fatal(err)
	}
	h, body, err := SplitFile(data)
	if err != nil || h.Origin != "front.md" || h.Lines == "" || !strings.Contains(body, "Alpha words fill") {
		t.Errorf("section read: header %+v err %v", h, err)
	}
	idx, err := st.ReadFile("pd", "INDEX.md")
	if err != nil || !strings.Contains(string(idx), "(../../docs/small.md)") {
		t.Errorf("root INDEX should link to the real files by relative path: %v\n%s", err, idx)
	}
}

func TestFolderIncludeIgnore(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		want          bool
	}{
		{"drafts", "drafts/wip.md", true},
		{"drafts", "a/drafts/wip.md", true},
		{"drafts", "drafts.md", false},
		{"*.mdx", "guide/setup.mdx", true},
		{"guide/**", "guide/a/b.md", true},
		{"guide/**", "guides/a.md", false},
		{"**/wip-*.md", "a/b/wip-1.md", true},
		{"**/wip-*.md", "wip-1.md", true},
		{"a/*/c.md", "a/b/c.md", true},
		{"a/*/c.md", "a/b/x/c.md", false},
		{"sub/deep", "sub/deep/note.md", true},
	} {
		if got := config.Match(tc.pattern, tc.path); got != tc.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}

// Search order: the phrase before the words apart, a heading hit before a
// text hit, and the file with more matching lines first. A hit also lists
// further matching lines of its file.
func TestSearchRanking(t *testing.T) {
	project := t.TempDir()
	docs := filepath.Join(project, "docs")
	writeDoc(t, docs, "a-apart.md", "# Apart\n\nThe retry happens later.\n\nA budget is set elsewhere.\n\nretry and then budget on one line.\n")
	writeDoc(t, docs, "b-once.md", "# Once\n\nfirst\n\nThe retry budget is five.\n")
	writeDoc(t, docs, "c-many.md", "# Many\n\nretry budget one\n\nretry budget two\n\nretry budget three\n\nretry budget four\n")
	writeDoc(t, docs, "d-heading.md", "# Heading doc\n\n## How the retry budget works\n\nText.\n\n```\n# retry budget in a code comment\n```\n")
	st := Open(filepath.Join(project, ".docli"))
	src := folderSource("pd")
	if err := st.SaveConfig(src); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Reindex(src); err != nil {
		t.Fatal(err)
	}
	ms, err := st.Search("retry budget", "pd", 0)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, m := range ms {
		order = append(order, m.Origin+":"+m.By)
	}
	want := "d-heading.md:content,c-many.md:content,b-once.md:content,a-apart.md:words"
	if got := strings.Join(order, ","); got != want {
		t.Fatalf("order:\n got %s\nwant %s", got, want)
	}
	many := ms[1]
	if many.Line != 3 || len(many.More) != 2 || many.More[0].Line != 5 || many.More[1].Line != 7 {
		t.Errorf("c-many.md should show line 3 and two more (5, 7): %+v", many)
	}
	// Words apart: the line that holds the most of them, not the first word seen.
	if apart := ms[3]; apart.Line != 7 || !strings.Contains(apart.Snippet, "on one line") {
		t.Errorf("a-apart.md: %+v", apart)
	}
}

// Issue 4: a query of several words, written the way a question is asked,
// must not need every word in one section. Hits go by how many of the words
// a section has and how rare they are; a title or heading beats a mention.
func TestSearchSomeOfTheWords(t *testing.T) {
	project := t.TempDir()
	docs := filepath.Join(project, "docs")
	writeDoc(t, docs, "a-mention.md", "# Notes\n\nA deploy ran. Later a backup was made, long after the deploy.\n")
	writeDoc(t, docs, "b-about.md", "# Recovery\n\n## Restore a backup after a failed deploy\n\nSteps.\n")
	writeDoc(t, docs, "c-rare.md", "# Other\n\nThe deploy failed once; we did restore it.\n")
	writeDoc(t, docs, "d-one-word.md", "# Unrelated\n\nOnly the deploy is named here.\n")
	for i := range 6 { // make "deploy" a common word
		writeDoc(t, docs, fmt.Sprintf("z-filler-%d.md", i), "# Filler\n\nThe deploy log.\n")
	}
	st := Open(filepath.Join(project, ".docli"))
	src := folderSource("pd")
	if err := st.SaveConfig(src); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Reindex(src); err != nil {
		t.Fatal(err)
	}
	// No file has "rollback": before, that alone gave 0 hits.
	ms, err := st.Search("how do I rollback a failed deploy and restore the backup?", "pd", 0)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, m := range ms {
		order = append(order, m.Origin)
		if m.By != "words" {
			t.Errorf("%s: match %q, want words", m.Origin, m.By)
		}
	}
	// b has the words in a heading; c has three of them in text; a has two,
	// one of them the common "deploy"; d has one word and is left out.
	if got, want := strings.Join(order, ","), "b-about.md,c-rare.md"; got != want {
		t.Fatalf("order:\n got %s\nwant %s", got, want)
	}
	if got, want := strings.Join(ms[0].Words, ","), "failed,deploy,restore,backup"; got != want {
		t.Errorf("words: got %s, want %s", got, want)
	}
	if ms[0].Line != 3 {
		t.Errorf("b-about.md should show the heading line 3: %+v", ms[0])
	}
	// One word of two is not a hit: a common word alone says nothing.
	if ms, _ := st.Search("deploy zebra", "pd", 0); len(ms) != 0 {
		t.Errorf("one word of two matched: %+v", ms)
	}
}

// Issue 6: looking up one field of a type is the most common docs question.
// The table row named by the query ranks before prose that mentions the
// word, and the row is the snippet. Issue 5: a section is found by its
// title under its file, the way the file's INDEX lists it.
func TestFieldRowFirstAndSectionByTitle(t *testing.T) {
	project := t.TempDir()
	docs := filepath.Join(project, "docs")
	writeDoc(t, docs, "a-prose.md", "# Events\n\nNot supported on this platform.\n\nAnother platform note.\n\nA third platform line.\n")
	writeDoc(t, docs, "b-type.md", "# WebApp\n\nIntro that names the platform once.\n\n## The model\n\n|Field|Type|Description|\n|---|---|---|\n|`platform`|String|The name of the platform.|\n|version|String|The version.|\n\n## Other part\n\n"+strings.Repeat("Filler line of text to make the file big enough to split.\n\n", 200))
	st := Open(filepath.Join(project, ".docli"))
	src := folderSource("pd")
	if err := st.SaveConfig(src); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Reindex(src); err != nil {
		t.Fatal(err)
	}
	ms, err := st.Search("platform", "pd", 0)
	if err != nil || len(ms) < 2 {
		t.Fatalf("search: %v %+v", err, ms)
	}
	if ms[0].Origin != "b-type.md" || !strings.HasPrefix(ms[0].Snippet, "|`platform`|String|") || ms[0].Line != 9 {
		t.Errorf("the field's row should be first and be the snippet: %+v", ms[0])
	}
	ms, _ = st.Search("name platform", "pd", 0)
	if len(ms) == 0 || !strings.HasPrefix(ms[0].Snippet, "|`platform`|") {
		t.Errorf("words hit should show the field's row: %+v", ms)
	}
	for _, ref := range []string{"b-type.md/The model", "b-type/the MODEL", "b-type.md/the-model"} {
		h, err := st.Find(ref, "pd")
		if err != nil || h.Path != "b-type.md/the-model.md" {
			t.Errorf("Find(%q) = %+v, %v", ref, h, err)
		}
	}
}

// A query that holds a title's own words finds that section first, word
// endings do not hide a hit, and a path matches whatever its case.
func TestSearchTitlePhraseStemsAndPathCase(t *testing.T) {
	project := t.TempDir()
	docs := filepath.Join(project, "docs")
	writeDoc(t, docs, "a-messages.md", "# Sending\n\nA bot sends messages to a chat. Messages to a bot arrive as updates.\n")
	writeDoc(t, docs, "b-more.md", "# Receiving\n\nMessages for the bot: each bot gets its messages in order.\n")
	writeDoc(t, docs, "Talk.md", "# Bot-to-Bot Communication\n\nTurn the mode on in the settings.\n")
	writeDoc(t, docs, "errors.md", "# Errors\n\nA deploy fails with a failure code when the upload breaks.\n")
	st := Open(filepath.Join(project, ".docli"))
	src := folderSource("pd")
	if err := st.SaveConfig(src); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Reindex(src); err != nil {
		t.Fatal(err)
	}
	ms, err := st.Search("bot to bot messages", "pd", 0)
	if err != nil || len(ms) == 0 || ms[0].Origin != "Talk.md" {
		t.Errorf("the section titled with the query's words should be first: %+v (%v)", ms, err)
	}
	ms, err = st.Search("failed deploys", "pd", 0)
	if err != nil || len(ms) == 0 || ms[0].Origin != "errors.md" {
		t.Errorf("\"failed deploys\" should find \"fails\" and \"deploy\": %+v (%v)", ms, err)
	}
	if got := stem("class") + " " + stem("options") + " " + stem("sendMessage") + " " + stem("failed"); got != "class option sendMessage fail" {
		t.Errorf("stem: %q", got)
	}
	hit, err := st.Find("talk", "pd")
	if err != nil || hit.Origin != "Talk.md" {
		t.Errorf("a path should match without regard to case: %+v (%v)", hit, err)
	}
}

// A section's short title (the words before a bracket) finds it, and a miss
// lists the file's sections so one retry is enough (issue #7).
func TestFindShortTitleAndSuggest(t *testing.T) {
	project := t.TempDir()
	docs := filepath.Join(project, "docs")
	writeDoc(t, docs, "deploy.md", "# Deploy\n\nIntro.\n\n"+section("Traps (each one was a real incident)", 150)+
		section("Rollback steps", 150)+section("Trapdoor", 150))
	st := Open(filepath.Join(project, ".docli"))
	src := folderSource("pd")
	if err := st.SaveConfig(src); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Reindex(src); err != nil {
		t.Fatal(err)
	}
	for ref, source := range map[string]string{"deploy.md/Traps": "pd", "deploy/traps": "pd", "pd/deploy.md/Traps": "", "Traps": "pd"} {
		h, err := st.Find(ref, source)
		if err != nil || h.Title != "Traps (each one was a real incident)" {
			t.Errorf("Find(%q) = %+v, %v", ref, h, err)
		}
	}
	// "Trap" is not a whole word of either title: no guess, but a hint.
	_, err := st.Find("deploy.md/Rollbak", "pd")
	var nf *NotFoundError
	if !errors.As(err, &nf) || !errors.Is(err, ErrNotFound) || len(nf.Suggestions) == 0 {
		t.Fatalf("want a not-found with suggestions, got %v", err)
	}
	if !strings.Contains(err.Error(), "did you mean") || !strings.Contains(err.Error(), "Rollback steps") {
		t.Errorf("hint should name the file's sections: %v", err)
	}
	// The closest spelling comes first, not the first path in order:
	// "rollback-steps" sorts before "trapdoor".
	for ref, want := range map[string]string{"deploy.md/Trapdor": "Trapdoor", "Rolback stps": "Rollback steps"} {
		_, err := st.Find(ref, "pd")
		if !errors.As(err, &nf) || len(nf.Suggestions) == 0 || nf.Suggestions[0].Title != want {
			t.Errorf("Find(%q): want %q suggested first, got %v", ref, want, err)
		}
	}
	if _, err := st.Find("deploy.md/Trap", "pd"); !errors.As(err, &nf) {
		t.Errorf("a half word must not match a title: %v", err)
	}
}
