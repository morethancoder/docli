package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morethancoder/docli/internal/store"
)

// Folder sources: a local folder of markdown indexed in place. These tests
// run from a temp project folder, like the global-store tests.

func put(t *testing.T, root, rel, text string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func part(title string) string {
	return "## " + title + "\n\n" + strings.Repeat(title+" text goes here. ", 180) + "\n\n"
}

const bigDoc = "# Billing\n\nHow billing works.\n\n"

// folderProject makes a project with a docs folder: two small files, one big
// one, and files that must be skipped.
func (e *env) folderProject() string {
	e.t.Helper()
	dir := e.project()
	put(e.t, dir, "docs/small.md", "# Small\n\nA short note about gizmos.\n")
	put(e.t, dir, "docs/billing.md", bigDoc+part("Plans")+part("Refunds")+"The refund window is 14 days.\n\n"+part("Invoices"))
	put(e.t, dir, "docs/guide/setup.mdx", "# Setup\n\nInstall the gizmo first.\n")
	put(e.t, dir, "docs/drafts/wip.md", "# Draft\n\nNot ready.\n")
	put(e.t, dir, "docs/.private/secret.md", "# Secret\n")
	put(e.t, dir, "docs/node_modules/dep/readme.md", "# Dep\n")
	put(e.t, dir, "docs/notes.txt", "gizmos, but not markdown")
	return dir
}

func (e *env) addFolder(args ...string) map[string]any {
	e.t.Helper()
	code, raw := e.json(append([]string{"add"}, args...)...)
	if code != 0 {
		e.t.Fatalf("add %v: %v", args, raw)
	}
	return data(raw)
}

func notes(raw map[string]any, status string) []map[string]any {
	var out []map[string]any
	for _, x := range raw["stale"].([]any) {
		if n := x.(map[string]any); n["status"] == status {
			out = append(out, n)
		}
	}
	return out
}

func TestFolderAddIndexesInPlace(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	d := e.addFolder("docs")
	if d["source"] != "docs" || d["source_kind"] != "local" || d["files"] != 4.0 || d["scope"] != scopeProject {
		t.Fatalf("add data: %v", d)
	}
	src, err := store.Open(filepath.Join(dir, ".docli")).Config("docs")
	if err != nil || src.Dir != "docs" {
		t.Fatalf("source.yaml should keep the folder relative to the project: %+v %v", src, err)
	}
	// Nothing but the rules, the record and the generated maps is stored.
	_ = filepath.WalkDir(filepath.Join(dir, ".docli", "docs"), func(p string, de os.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(filepath.Join(dir, ".docli", "docs"), p)
		if rel != "source.yaml" && !strings.HasPrefix(rel, ".meta") && filepath.Base(rel) != "INDEX.md" {
			t.Errorf("a copy was stored: %s", rel)
		}
		return nil
	})

	// list: kind, real-file count, and per-file tokens on request.
	_, raw := e.json("list", "--files")
	row := list(raw)[0]
	if row["source_kind"] != "local" || row["files"] != 4.0 {
		t.Errorf("list row: %v", row)
	}
	ft := row["file_tokens"].([]any)
	if len(ft) != 4 || ft[0].(map[string]any)["path"] != "billing.md" || ft[0].(map[string]any)["tokens"].(float64) < 1500 {
		t.Errorf("file_tokens: %v", ft)
	}
	_, raw = e.json("list")
	if _, has := list(raw)[0]["file_tokens"]; has {
		t.Error("file_tokens should need --files")
	}
}

func TestFolderIncludeIgnoreSaved(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	d := e.addFolder("docs", "--name", "pd", "--ignore", "drafts")
	if d["files"] != 3.0 {
		t.Fatalf("--ignore drafts: %v files", d["files"])
	}
	put(t, dir, "docs/drafts/later.md", "# Later\n\nzebracorn\n")
	if _, raw := e.json("search", "zebracorn"); len(raw["data"].([]any)) != 0 {
		t.Error("the saved ignore pattern should hide a new draft")
	}
	d = e.addFolder("docs", "--name", "guide", "--include", "guide/**")
	if d["files"] != 1.0 {
		t.Errorf("--include guide/**: %v files", d["files"])
	}
	// --include on a web source is refused.
	if code, raw := e.json("add", e.srv.URL+"/llms.md", "--name", "sdk", "--include", "x"); code == 0 || errCode(raw) != "usage" {
		t.Errorf("--include on a web source: %v", raw)
	}
}

func TestFolderInspectWritesNothing(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	code, raw := e.json("inspect", "docs", "--name", "pd")
	d := data(raw)
	if code != 0 || d["files"] != 4.0 || d["parser"] != "folder" || len(d["tree"].([]any)) == 0 {
		t.Fatalf("inspect: %v", raw)
	}
	if _, err := os.Stat(filepath.Join(dir, ".docli")); !os.IsNotExist(err) {
		t.Error("inspect wrote something")
	}
}

func TestFolderShow(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	e.addFolder("docs", "--name", "pd")

	// A small file comes back whole.
	_, raw := e.json("show", "pd", "small")
	d := data(raw)
	real, _ := os.ReadFile(filepath.Join(dir, "docs", "small.md"))
	if d["origin"] != "small.md" || d["lines"] != "1-3" || d["source_kind"] != "local" || !strings.HasSuffix(d["content"].(string), string(real)) {
		t.Errorf("small file: %v", d)
	}
	if got, _ := filepath.EvalSymlinks(d["file"].(string)); !strings.HasSuffix(got, filepath.Join("docs", "small.md")) {
		t.Errorf("file should be the real file, got %v", d["file"])
	}
	if d["updated_at"] == nil {
		t.Error("no updated_at")
	}

	// A big file comes back as an outline.
	_, raw = e.json("show", "pd", "billing.md")
	d = data(raw)
	if d["kind"] != "index" || d["origin"] != "billing.md" || !strings.Contains(d["content"].(string), "Refunds · section") ||
		strings.Contains(d["content"].(string), "The refund window") {
		t.Errorf("big file should be an outline: %v", d)
	}
	if d["tokens"].(float64) > 400 {
		t.Errorf("outline costs %v tokens", d["tokens"])
	}

	// One section: only its lines, exactly as in the file.
	for _, ref := range []string{"billing.md/Refunds", "billing/Refunds", "Refunds"} {
		_, raw = e.json("show", "pd", ref)
		d = data(raw)
		var from, to int
		if _, err := fmtSscan(d["lines"], &from, &to); err != nil {
			t.Fatalf("show %s: lines %v: %v", ref, d["lines"], err)
		}
		full, _ := os.ReadFile(filepath.Join(dir, "docs", "billing.md"))
		want := strings.Join(strings.SplitAfter(string(full), "\n")[from-1:to], "")
		if !strings.HasPrefix(want, "## Refunds\n") || !strings.Contains(want, "The refund window is 14 days.") || strings.Contains(want, "## Invoices") {
			t.Fatalf("show %s: lines %d-%d are not the Refunds section", ref, from, to)
		}
		if !strings.HasSuffix(d["content"].(string), want) || strings.Contains(d["content"].(string), "Plans text") {
			t.Errorf("show %s: content is not exactly lines %d-%d", ref, from, to)
		}
	}

	// tree works; diff and changelog point to git.
	if code, raw := e.json("tree", "pd"); code != 0 || len(raw["data"].([]any)) == 0 {
		t.Errorf("tree: %v", raw)
	}
	for _, cmd := range []string{"diff", "changelog"} {
		code, raw := e.json(cmd, "pd")
		if code != 1 || errCode(raw) != "usage" || !strings.Contains(raw["error"].(map[string]any)["message"].(string), "git") {
			t.Errorf("%s on a folder source: %v", cmd, raw)
		}
	}
	// No git here and no covers: no doc-against-code note.
	if n := notes(raw, "may_stale"); len(n) != 0 {
		t.Errorf("unexpected may_stale: %v", n)
	}
}

func fmtSscan(v any, from, to *int) (int, error) {
	s, _ := v.(string)
	a, b, _ := strings.Cut(s, "-")
	var err error
	if *from, err = atoi(a); err != nil {
		return 0, err
	}
	*to, err = atoi(b)
	return 2, err
}

func atoi(s string) (int, error) {
	var n int
	err := json.Unmarshal([]byte(s), &n)
	return n, err
}

func TestFolderReadsAreLive(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	e.addFolder("docs", "--name", "pd")
	manifest := filepath.Join(dir, ".docli", "pd", ".meta", "manifest.json")
	before, _ := os.ReadFile(manifest)

	// An edit, a new file and a deleted file show on the very next read.
	put(t, dir, "docs/small.md", "# Small\n\nNow about quokkas.\n")
	put(t, dir, "docs/new.md", "# Fresh\n\nA platypus fact.\n")
	if err := os.Remove(filepath.Join(dir, "docs", "guide", "setup.mdx")); err != nil {
		t.Fatal(err)
	}
	if _, raw := e.json("show", "pd", "small"); !strings.Contains(data(raw)["content"].(string), "quokkas") {
		t.Error("the edit is not in the next read")
	}
	if _, raw := e.json("search", "platypus"); len(raw["data"].([]any)) != 1 {
		t.Errorf("the new file is not found: %v", raw["data"])
	}
	if code, raw := e.json("show", "pd", "setup"); code != 1 || errCode(raw) != "not_found" {
		t.Errorf("the deleted file is still there: %v", raw)
	}
	// In the project store that read saved the refreshed index.
	if after, _ := os.ReadFile(manifest); string(after) == string(before) || !strings.Contains(string(after), "new.md") {
		t.Error("the project index was not refreshed by the read")
	}
}

func TestFolderSyncAndCheck(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	e.addFolder("docs", "--name", "pd")
	manifest := filepath.Join(dir, ".docli", "pd", ".meta", "manifest.json")
	before, _ := os.ReadFile(manifest)

	put(t, dir, "docs/small.md", "# Small\n\nChanged.\n")
	put(t, dir, "docs/new.md", "# Fresh\n\nAdded.\n")
	_ = os.Remove(filepath.Join(dir, "docs", "drafts", "wip.md"))

	// check reports the counts and writes nothing.
	code, raw := e.json("check", "pd")
	st := raw["data"].([]any)[0].(map[string]any)
	if code != 0 || st["status"] != "stale" || !strings.Contains(st["message"].(string), "1 added, 1 changed, 1 removed") {
		t.Errorf("check: %v", raw)
	}
	if after, _ := os.ReadFile(manifest); string(after) != string(before) {
		t.Error("check wrote the index")
	}
	// sync saves it and names the files.
	_, raw = e.json("sync", "pd")
	d := raw["data"].([]any)[0].(map[string]any)
	if d["changed"] != true || d["version"] != 2.0 || d["added"].([]any)[0] != "new.md" ||
		d["changed_files"].([]any)[0] != "small.md" || d["removed"].([]any)[0] != "drafts/wip.md" {
		t.Errorf("sync: %v", d)
	}
	_, raw = e.json("check", "pd")
	if st := raw["data"].([]any)[0].(map[string]any); st["status"] != "fresh" {
		t.Errorf("check after sync: %v", st)
	}
	_, raw = e.json("sync", "pd")
	if d := raw["data"].([]any)[0].(map[string]any); d["changed"] != false {
		t.Errorf("a second sync should change nothing: %v", d)
	}
}

func TestFolderRemoveKeepsDocs(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	e.addFolder("docs", "--name", "pd")
	if code, raw := e.json("remove", "pd"); code != 0 {
		t.Fatalf("remove: %v", raw)
	}
	if _, err := os.Stat(filepath.Join(dir, ".docli", "pd")); !os.IsNotExist(err) {
		t.Error("the index is still there")
	}
	for _, f := range []string{"small.md", "billing.md", "guide/setup.mdx", "drafts/wip.md"} {
		if _, err := os.Stat(filepath.Join(dir, "docs", filepath.FromSlash(f))); err != nil {
			t.Errorf("remove deleted a doc: %v", err)
		}
	}
}

func TestFolderSearchWithWebSource(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	if code, raw := e.json("add", e.srv.URL+"/llms.md", "--name", "sdk", "--file-level", "3"); code != 0 {
		t.Fatalf("add web: %v", raw)
	}
	put(t, dir, "docs/widgets.md", "# Notes on widgets\n\nOur own take.\n\nWe call createWidget twice.\n")
	e.addFolder("docs", "--name", "pd")

	_, raw := e.json("search", "createWidget")
	kinds := map[string]map[string]any{}
	for _, h := range list(raw) {
		if h["updated_at"] == nil || h["source"] == nil {
			t.Errorf("hit without source or updated_at: %v", h)
		}
		if _, seen := kinds[h["source_kind"].(string)]; !seen {
			kinds[h["source_kind"].(string)] = h
		}
	}
	if kinds["web"] == nil || kinds["local"] == nil {
		t.Fatalf("one search should cover web and local sources: %v", raw["data"])
	}
	// A local hit points into the real file: the line matches grep -n.
	h := kinds["local"]
	if h["origin"] != "widgets.md" || h["line"] != 5.0 || !strings.Contains(h["snippet"].(string), "createWidget twice") {
		t.Errorf("local hit: %v", h)
	}
	// And inside a section of a big file.
	_, raw = e.json("search", "refund window")
	h = list(raw)[0]
	full, _ := os.ReadFile(filepath.Join(dir, "docs", "billing.md"))
	want := 0
	for i, l := range strings.Split(string(full), "\n") {
		if strings.Contains(l, "The refund window") {
			want = i + 1
		}
	}
	if h["path"] != "billing.md/Refunds.md" || h["origin"] != "billing.md" || int(h["line"].(float64)) != want {
		t.Errorf("section hit: %v, want line %d", h, want)
	}
	// Human output says the kind and age too.
	_, out, _ := e.exec("search", "createWidget")
	if !strings.Contains(out, "· local · edited") || !strings.Contains(out, "· web · synced") || !strings.Contains(out, "widgets.md:5:") {
		t.Errorf("text output:\n%s", out)
	}
}

func TestFolderGlobal(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	d := e.addFolder("docs", "--name", "shared", "--global")
	if d["scope"] != scopeGlobal {
		t.Fatalf("add --global: %v", d)
	}
	src, err := store.Open(e.global).Config("shared")
	if err != nil || !filepath.IsAbs(src.Dir) {
		t.Fatalf("a global folder source keeps an absolute path: %+v %v", src, err)
	}
	manifest := filepath.Join(e.global, "shared", ".meta", "manifest.json")
	before, _ := os.ReadFile(manifest)

	// Another project reads it, live, and the read does not write the global store.
	e.project()
	put(t, dir, "docs/small.md", "# Small\n\nNow about axolotls.\n")
	_, raw := e.json("show", "shared", "small")
	if d := data(raw); d["scope"] != scopeGlobal || !strings.Contains(d["content"].(string), "axolotls") {
		t.Errorf("global live read: %v", d)
	}
	if after, _ := os.ReadFile(manifest); string(after) != string(before) {
		t.Error("a plain read wrote the global index")
	}
	// --latest on that one source saves it.
	if code, raw := e.json("show", "shared", "small", "--latest"); code != 0 {
		t.Fatalf("--latest: %v", raw)
	}
	mid, _ := os.ReadFile(manifest)
	if string(mid) == string(before) {
		t.Error("--latest did not save the global index")
	}
	// And so does sync --global.
	put(t, dir, "docs/more.md", "# More\n\nText.\n")
	if code, raw := e.json("sync", "--global", "shared"); code != 0 || raw["data"].([]any)[0].(map[string]any)["added"].([]any)[0] != "more.md" {
		t.Errorf("sync --global: %v", raw)
	}
}

// ---- doc against code ----

func git(t *testing.T, dir string, when time.Time, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	stamp := when.Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestFolderMayStale(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := newEnv(t)
	dir := e.project()
	day1 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	day2 := day1.Add(48 * time.Hour)

	put(t, dir, "docs/billing.md", "---\ncovers: [backend/billing/**]\n---\n\n# Billing\n\nPlans cost money.\n")
	put(t, dir, "docs/auth.md", "---\ncovers: [backend/auth]\n---\n\n# Auth\n\nTokens rotate.\n")
	put(t, dir, "docs/mapped.md", "# Mapped\n\nThis doc has no header; source.yaml says what it covers.\n")
	put(t, dir, "docs/header-wins.md", "---\ncovers: [backend/auth/**]\n---\n\n# Header wins\n\nThe map below names billing for this file too.\n")
	put(t, dir, "docs/free.md", "# Free\n\nCovers nothing.\n")
	put(t, dir, "backend/billing/plans.go", "package billing\n")
	put(t, dir, "backend/auth/token.go", "package auth\n")
	put(t, dir, ".gitignore", ".docli/\n")
	git(t, dir, day1, "init", "-q")
	git(t, dir, day1, "add", "-A")
	git(t, dir, day1, "commit", "-q", "-m", "first")
	// Only the billing code moves on.
	put(t, dir, "backend/billing/plans.go", "package billing\n\nconst Free = 0\n")
	git(t, dir, day2, "add", "-A")
	git(t, dir, day2, "commit", "-q", "-m", "change plans")

	e.addFolder("docs", "--name", "pd")
	cfg := filepath.Join(dir, ".docli", "pd", "source.yaml")
	y, _ := os.ReadFile(cfg)
	if err := os.WriteFile(cfg, append(y, []byte("covers:\n  mapped.md: [backend/billing/plans.go]\n  header-wins.md: [backend/billing/**]\n")...), 0o644); err != nil {
		t.Fatal(err)
	}

	// show: the doc whose code moved gets a note with both dates.
	_, raw := e.json("show", "pd", "billing")
	n := notes(raw, "may_stale")
	if len(n) != 1 || n[0]["path"] != "billing.md" || n[0]["covers"] != "backend/billing/**" || n[0]["source"] != "pd" ||
		!strings.HasPrefix(n[0]["code_changed_at"].(string), "2026-03-03") || !strings.HasPrefix(n[0]["doc_changed_at"].(string), "2026-03-01") {
		t.Fatalf("show billing: stale = %v", raw["stale"])
	}
	if d := data(raw); !strings.HasPrefix(d["updated_at"].(string), "2026-03-01T12:00:00") {
		t.Errorf("a committed doc's updated_at is its last commit: %v", d["updated_at"])
	}
	// A doc whose code did not move: no note.
	if _, raw := e.json("show", "pd", "auth"); len(notes(raw, "may_stale")) != 0 {
		t.Errorf("auth: %v", raw["stale"])
	}
	// The source.yaml map covers a doc with no header.
	if _, raw := e.json("show", "pd", "mapped"); len(notes(raw, "may_stale")) != 1 {
		t.Errorf("mapped: %v", raw["stale"])
	}
	// The doc's own header wins over the map.
	if _, raw := e.json("show", "pd", "header-wins"); len(notes(raw, "may_stale")) != 0 {
		t.Errorf("header-wins: %v", raw["stale"])
	}
	// search: a note for each stale doc among the hits, once.
	_, raw = e.json("search", "plans cost money")
	if n := notes(raw, "may_stale"); len(n) != 1 || n[0]["path"] != "billing.md" {
		t.Errorf("search: %v", raw["stale"])
	}
	// check: every stale doc.
	_, raw = e.json("check", "pd")
	var stale []string
	for _, x := range raw["data"].([]any) {
		if n := x.(map[string]any); n["status"] == "may_stale" {
			stale = append(stale, n["path"].(string))
		}
	}
	if strings.Join(stale, ",") != "billing.md,mapped.md" {
		t.Errorf("check: may_stale for %v", stale)
	}
	// Text output warns too.
	_, _, errOut := e.exec("show", "pd", "billing")
	if !strings.Contains(errOut, "billing.md may be out of date") || !strings.Contains(errOut, "2026-03-03") {
		t.Errorf("text warning: %q", errOut)
	}
	// What git said is kept per HEAD commit.
	cache, err := os.ReadFile(filepath.Join(dir, ".docli", "pd", ".meta", "git.json"))
	if err != nil || !strings.Contains(string(cache), `"head"`) || !strings.Contains(string(cache), "backend/billing/**") {
		t.Errorf("git cache: %v %s", err, cache)
	}

	// Editing the doc (uncommitted) makes it newer than the code: the note goes.
	put(t, dir, "docs/billing.md", "---\ncovers: [backend/billing/**]\n---\n\n# Billing\n\nPlans cost money. Free is 0.\n")
	_, raw = e.json("show", "pd", "billing")
	if len(notes(raw, "may_stale")) != 0 {
		t.Errorf("an edited doc is not stale: %v", raw["stale"])
	}
	if d := data(raw); strings.HasPrefix(d["updated_at"].(string), "2026-03") {
		t.Errorf("an uncommitted doc's updated_at is its file time: %v", d["updated_at"])
	}
	// docli never edited a doc or the repo's files.
	out, _ := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
	if strings.TrimSpace(string(out)) != "M docs/billing.md" {
		t.Errorf("git status after docli ran: %q", out)
	}
}

// ---- docli agents ----

func TestAgentsBlock(t *testing.T) {
	e := newEnv(t)
	dir := e.project()
	file := filepath.Join(dir, "AGENTS.md")

	code, raw := e.json("agents")
	if d := data(raw); code != 0 || d["created"] != true || d["changed"] != true {
		t.Fatalf("first run: %v", raw)
	}
	first, _ := os.ReadFile(file)
	if !strings.Contains(string(first), agentsStart) || !strings.Contains(string(first), "docli search") {
		t.Fatalf("block missing:\n%s", first)
	}
	if low := strings.ToLower(string(first)); strings.Contains(low, "claude") {
		t.Error("the AGENTS.md block must not be Claude-only")
	}
	// A second run changes nothing.
	_, raw = e.json("agents")
	if d := data(raw); d["changed"] != false {
		t.Errorf("second run: %v", d)
	}
	if again, _ := os.ReadFile(file); string(again) != string(first) {
		t.Error("second run rewrote the file")
	}
	// An older block is replaced; the rest of the file is kept.
	old := "# My project\n\nKeep this line.\n\n" + agentsStart + "\nold docli text\n" + agentsEnd + "\n\n## After\n\nAnd this one.\n"
	if err := os.WriteFile(file, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	e.json("agents")
	got, _ := os.ReadFile(file)
	s := string(got)
	if !strings.HasPrefix(s, "# My project\n\nKeep this line.\n\n"+agentsStart) || !strings.HasSuffix(s, agentsEnd+"\n\n## After\n\nAnd this one.\n") ||
		strings.Contains(s, "old docli text") || strings.Count(s, agentsStart) != 1 {
		t.Errorf("merge:\n%s", s)
	}
	// A file without a block gets one at the end.
	_ = os.WriteFile(file, []byte("# Rules\n\nBe kind.\n"), 0o644)
	e.json("agents")
	got, _ = os.ReadFile(file)
	if !strings.HasPrefix(string(got), "# Rules\n\nBe kind.\n\n"+agentsStart) {
		t.Errorf("append:\n%s", got)
	}
}

// A search shows the best 10 hits by default and says how many more there
// are; a folder source's saved rules name nothing that only a web source has.
func TestSearchDefaultLimitAndFolderRules(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	for i := range 14 {
		put(t, dir, fmt.Sprintf("docs/many/n%02d.md", i), fmt.Sprintf("# Note %d\n\nThe quokkaword is here.\n", i))
	}
	e.addFolder("docs", "--name", "pd")
	_, raw := e.json("search", "quokkaword")
	hint, _ := raw["hint"].(string)
	if n := len(raw["data"].([]any)); n != 10 || !strings.Contains(hint, "best 10 of 14") {
		t.Errorf("default search: %d hits, hint %q", n, hint)
	}
	if _, raw := e.json("search", "quokkaword", "--limit", "0"); len(raw["data"].([]any)) != 14 || raw["hint"] != nil {
		t.Errorf("--limit 0: %d hits, hint %v", len(raw["data"].([]any)), raw["hint"])
	}
	b, err := os.ReadFile(filepath.Join(dir, ".docli", "pd", "source.yaml"))
	if err != nil || strings.Contains(string(b), "render:") || strings.Contains(string(b), "check_every:") {
		t.Errorf("a folder source's rules name web-only settings: %s (%v)", b, err)
	}
}

// read answers in one call: the best section's text, more while they fit the
// budget, the rest listed; a section over the budget is cut around the match.
func TestReadPrintsBestSections(t *testing.T) {
	e := newEnv(t)
	dir := e.folderProject()
	long := "# Long\n\n" + strings.Repeat("Padding line that says little.\n\n", 200) + "The wombatword limit is 42.\n\n" + strings.Repeat("More padding after it.\n\n", 200)
	put(t, dir, "docs/long.md", long)
	e.addFolder("docs", "--name", "pd")
	_, raw := e.json("read", "gizmos")
	d := data(raw)
	secs := d["sections"].([]any)
	if len(secs) == 0 || !strings.Contains(secs[0].(map[string]any)["content"].(string), "A short note about gizmos") {
		t.Fatalf("read gizmos: %v", raw)
	}
	if strings.Contains(secs[0].(map[string]any)["content"].(string), "---") {
		t.Error("the YAML header should not be printed")
	}
	_, raw = e.json("read", "wombatword", "--budget", "200")
	d = data(raw)
	s := d["sections"].([]any)[0].(map[string]any)
	if s["partial"] != true || s["tokens"].(float64) > 220 || !strings.Contains(s["content"].(string), "limit is 42") {
		t.Errorf("a section over the budget should be cut: partial=%v tokens=%v", s["partial"], s["tokens"])
	}
	if code, raw := e.json("read", "nosuchwordanywhere"); code != 0 || raw["hint"] == nil || len(data(raw)["sections"].([]any)) != 0 {
		t.Errorf("a miss: %v", raw)
	}
}
