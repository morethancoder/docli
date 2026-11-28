package cli

// Folder sources in the command layer: adding and previewing a folder, how
// old a doc is, and the "may be stale" note for a doc whose code moved on.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/morethancoder/docli/internal/config"
	"github.com/morethancoder/docli/internal/gitlog"
	"github.com/morethancoder/docli/internal/plan"
	"github.com/morethancoder/docli/internal/store"
)

// folderOf returns the rules of a folder source, or nil for a web source.
func folderOf(r srcRef) *config.Source {
	src, err := r.St.Config(r.Name)
	if err != nil || !src.Folder() {
		return nil
	}
	return src
}

// dirArg reports whether an add/inspect argument is a folder on disk.
func dirArg(arg string) (string, bool) {
	if strings.Contains(arg, "://") {
		return "", false
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", false
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return "", false
	}
	return abs, true
}

// dirFor is how a folder is saved in source.yaml: relative to the project
// root when it is inside the project, else absolute (always, in the global
// store).
func (a *app) dirFor(abs string) string {
	if a.scope == scopeProject {
		if rel, err := filepath.Rel(filepath.Dir(a.store.Root), abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return abs
}

// resolveFolder builds the rules of a folder source: the saved ones when the
// name exists, then the flags given.
func (a *app) resolveFolder(abs string, r *ruleFlags) (*config.Source, bool, error) {
	name := r.name
	if name == "" {
		name = config.NameFromDir(abs)
	}
	src, saved := &config.Source{Name: name}, false
	if a.store.Has(name) {
		s, err := a.store.Config(name)
		if err != nil {
			return nil, false, err
		}
		if !s.Folder() {
			return nil, false, errf("usage", "source %q exists and is not a folder source; pick another --name", name)
		}
		src, saved = s, true
	}
	src.Dir = a.dirFor(abs)
	return src, saved, nil
}

// addFolder indexes a folder source and saves the index.
func (a *app) addFolder(src *config.Source) (AddData, error) {
	if err := a.store.SaveConfig(src); err != nil {
		return AddData{}, err
	}
	res, warns, err := a.store.Reindex(src)
	if err != nil {
		return AddData{}, err
	}
	if warns == nil {
		warns = []string{}
	}
	return AddData{Result: res, Scope: a.scope, Dir: a.store.Dir(src.Name), Parser: "folder", SourceKind: store.KindLocal,
		Folder: a.store.FolderRoot(src), Coverage: plan.Coverage{OK: true}, Warnings: warns}, nil
}

func printFolderAdd(a *app, w io.Writer, d AddData) {
	fmt.Fprintf(w, "%s %s v%d · %d files · %s · indexed in place from %s\n", styled(a, okS, "✓"), styled(a, boldS, d.Source),
		d.Version, d.Files, tok(d.Tokens), a.rel(d.Folder))
	if d.Changed && d.Version > 1 {
		fmt.Fprintf(w, "  %s added, %s changed, %s removed\n", styled(a, addS, fmt.Sprint(len(d.Added))),
			styled(a, warnS, fmt.Sprint(len(d.Modified))), styled(a, delS, fmt.Sprint(len(d.Removed))))
	}
	for _, warn := range d.Warnings {
		fmt.Fprintf(w, "  %s %s\n", styled(a, warnS, "warning:"), warn)
	}
}

// inspectFolder previews a folder source without writing an index.
func (a *app) inspectFolder(src *config.Source, saved bool, depth int) (InspectData, error) {
	m, err := a.store.PreviewFolder(src)
	if err != nil {
		return InspectData{}, err
	}
	d := InspectData{Source: src, Saved: saved, Parser: "folder", Title: m.Title, Headings: map[string]int{},
		Coverage: plan.Coverage{OK: true}, Warnings: m.Warnings}
	if d.Warnings == nil {
		d.Warnings = []string{}
	}
	d.Files, d.Tokens = m.Counts()
	var items []treeItem
	for p, f := range m.Files {
		if f.Index {
			d.Folders++
		} else if d.Largest == nil || f.Tokens > d.Largest.Tokens {
			d.Largest = &PlanItem{Path: p, Title: f.Title, Kind: f.Kind, Tokens: f.Tokens}
		}
		items = append(items, treeItem{path: p, title: f.Title, kind: f.Kind, tokens: f.Tokens, index: f.Index})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].path < items[j].path })
	fillFolderTotals(items, m)
	d.Tree = buildTree(items, "", depth)
	return d, nil
}

func printFolderInspect(a *app, w io.Writer, d InspectData) {
	fmt.Fprintf(w, "%s  %s\n", styled(a, titleS, d.Source.Name), styled(a, dimS, a.rel(a.store.FolderRoot(d.Source))))
	fmt.Fprintf(w, "local folder, indexed in place · read whole under %d tok · split over that by headings (max %d tok)\n",
		d.Source.CollapseTokens, d.Source.MaxTokens)
	if len(d.Source.Include)+len(d.Source.Ignore) > 0 {
		fmt.Fprintf(w, "include: %s · ignore: %s\n", strings.Join(d.Source.Include, ", "), strings.Join(d.Source.Ignore, ", "))
	}
	fmt.Fprintf(w, "plan: %d files · %s", d.Files, tok(d.Tokens))
	if d.Largest != nil {
		fmt.Fprintf(w, " · largest entry %s (%s)", d.Largest.Path, tok(d.Largest.Tokens))
	}
	fmt.Fprintln(w)
	for _, warn := range d.Warnings {
		fmt.Fprintf(w, "%s %s\n", styled(a, warnS, "warning:"), warn)
	}
	fmt.Fprintln(w)
	printTree(a, w, d.Source.Name+"/", d.Tree)
	if d.Saved {
		fmt.Fprintf(w, "\nrules saved to %s\n", a.rel(filepath.Join(a.store.Dir(d.Source.Name), "source.yaml")))
	} else {
		fmt.Fprintln(w, styled(a, dimS, "\nnothing written; --save keeps these rules, `docli add` saves the index"))
	}
}

// ---- age and doc-against-code staleness ----

// gitCache is what docli remembers from git for one folder source, valid
// while HEAD stays the same.
type gitCache struct {
	Head   string                   `json:"head"`
	Times  map[string]int64         `json:"times"`  // last commit time per file under the folder
	Covers map[string]gitlog.Commit `json:"covers"` // last commit per covered path ("" hash: none)
}

type docGit struct {
	repo    *gitlog.Repo
	root    string // the source's folder
	cache   gitCache
	dirty   map[string]bool
	changed bool
	path    string // where the cache is saved; "" keeps it in memory
}

// gitFor opens the git view of a folder source once per command. It is nil
// outside a git repository.
func (a *app) gitFor(r srcRef, src *config.Source) *docGit {
	key := r.St.Root + "\x00" + r.Name
	if g, ok := a.gits[key]; ok {
		return g
	}
	if a.gits == nil {
		a.gits = map[string]*docGit{}
	}
	root := r.St.FolderRoot(src)
	repo := gitlog.Open(root)
	if repo == nil {
		a.gits[key] = nil
		return nil
	}
	g := &docGit{repo: repo, root: root, dirty: repo.Dirty()}
	if !r.St.ReadOnly {
		g.path = r.St.MetaFile(r.Name, "git.json")
	}
	if data, err := os.ReadFile(r.St.MetaFile(r.Name, "git.json")); err == nil {
		_ = json.Unmarshal(data, &g.cache)
	}
	if g.cache.Head != repo.Head || g.cache.Times == nil || g.cache.Covers == nil {
		g.cache = gitCache{Head: repo.Head, Times: repo.FileTimes(), Covers: map[string]gitlog.Commit{}}
		g.changed = true
	}
	a.gits[key] = g
	return g
}

// saveGit keeps what was learned from git for the next command.
func (a *app) saveGit() {
	for _, g := range a.gits {
		if g == nil || !g.changed || g.path == "" {
			continue
		}
		if data, err := json.Marshal(g.cache); err == nil {
			if os.MkdirAll(filepath.Dir(g.path), 0o755) == nil {
				_ = os.WriteFile(g.path, append(data, '\n'), 0o644)
			}
		}
		g.changed = false
	}
}

// editedAt is when a doc last changed: its last commit, or the file's
// modified time when it has uncommitted edits or there is no git.
func editedAt(g *docGit, root, origin string) time.Time {
	if g != nil {
		key := g.repo.Prefix + origin
		if t := g.cache.Times[key]; t > 0 && !g.dirty[key] {
			return time.Unix(t, 0).UTC()
		}
	}
	if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(origin))); err == nil {
		return st.ModTime().UTC()
	}
	return time.Time{}
}

func (g *docGit) cover(pattern string) (gitlog.Commit, bool) {
	c, ok := g.cache.Covers[pattern]
	if !ok {
		c, _ = g.repo.Last(pattern)
		g.cache.Covers[pattern] = c
		g.changed = true
	}
	return c, c.Hash != ""
}

// localInfo is a folder source's view for one command.
type localInfo struct {
	src *config.Source
	m   *store.Manifest
	g   *docGit
}

func (a *app) local(r srcRef) *localInfo {
	src := folderOf(r)
	if src == nil {
		return nil
	}
	m, err := r.St.Manifest(r.Name)
	if err != nil {
		return nil
	}
	return &localInfo{src: src, m: m, g: a.gitFor(r, src)}
}

func (l *localInfo) editedAt(r srcRef, origin string) time.Time {
	return editedAt(l.g, r.St.FolderRoot(l.src), origin)
}

// docNotes adds a "may be stale" note for each of the docs whose covered
// code has a commit newer than the doc's last edit. Reported, never fixed.
func (a *app) docNotes(r srcRef, l *localInfo, origins []string) {
	if l == nil || l.g == nil || a.noCheck {
		return
	}
	for _, origin := range origins {
		o := l.m.Origins[origin]
		if o == nil || len(o.Covers) == 0 || a.noted[r.Name+"\x00"+origin] {
			continue
		}
		doc := l.editedAt(r, origin)
		var moved gitlog.Commit
		var path string
		for _, p := range o.Covers {
			if c, ok := l.g.cover(p); ok && c.Time > doc.Unix() && c.Time > moved.Time {
				moved, path = c, p
			}
		}
		if path == "" {
			continue
		}
		if a.noted == nil {
			a.noted = map[string]bool{}
		}
		a.noted[r.Name+"\x00"+origin] = true
		code := time.Unix(moved.Time, 0).UTC()
		a.notes = append(a.notes, StaleNote{Source: r.Name, Scope: r.Scope, Status: "may_stale", CheckedAt: time.Now().UTC(),
			Path: origin, Covers: path, CodeAt: code, DocAt: doc,
			Message: fmt.Sprintf("%s may be out of date: %s changed on %s (%s), after the doc's last edit on %s. Check it against the code before relying on it",
				origin, path, code.Format("2006-01-02"), moved.Hash, doc.Format("2006-01-02"))})
	}
}

// folderCheck is `docli check` for a folder source: what changed since the
// saved index (nothing is written), then every doc whose code moved on.
func (a *app) folderCheck(r srcRef) ([]StaleNote, error) {
	ch, err := r.St.FolderChanges(r.Name)
	if err != nil {
		return nil, err
	}
	n := StaleNote{Source: r.Name, Scope: r.Scope, Status: "fresh", CheckedAt: time.Now().UTC(),
		Message: fmt.Sprintf("index is current: %d files (checked just now)", ch.Files)}
	if ch.Changed {
		name := r.Name
		if r.Scope == scopeGlobal {
			name = "--global " + name
		}
		n.Status = "stale"
		n.Message = fmt.Sprintf("%d added, %d changed, %d removed since the saved index. Reads already use the files as they are; save the index with: docli sync %s",
			len(ch.Added), len(ch.Modified), len(ch.Removed), name)
	}
	before := len(a.notes)
	if l := a.local(r); l != nil {
		origins := make([]string, 0, len(l.m.Origins))
		for o := range l.m.Origins {
			origins = append(origins, o)
		}
		sort.Strings(origins)
		a.docNotes(r, l, origins)
	}
	out := append([]StaleNote{n}, a.notes[before:]...)
	a.notes = a.notes[:before]
	return out, nil
}
