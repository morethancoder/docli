package store

// Folder sources: a local folder of markdown files, indexed in place.
//
// Nothing is copied. The manifest lists entries (a whole small file, or one
// section of a big file) as line ranges of the real files, and ReadFile
// serves those lines as they are on disk now. Under .docli/<name>/ there is
// only source.yaml, .meta/ and the generated INDEX.md maps.
//
// Every read walks and hashes the folder first (no network), so an edit shows
// on the next command. The saved index is rewritten when it differs, unless
// the store is ReadOnly (the global store on a plain read), where the fresh
// index lives in memory for that command only.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/morethancoder/docli/internal/config"
	"github.com/morethancoder/docli/internal/fetch"
	"github.com/morethancoder/docli/internal/outline"
	"github.com/morethancoder/docli/internal/parse"
	"github.com/morethancoder/docli/internal/plan"
)

// Kinds of source, reported as source_kind.
const (
	KindWeb   = "web"
	KindLocal = "local"
)

// folderIndexer is part of the rules hash: bump it when the way a folder is
// indexed changes, so saved indexes are rebuilt.
const folderIndexer = "2"

// maxDocBytes skips files that are too big to be docs.
const maxDocBytes = 8 << 20

// Origin is one real file of a folder source.
type Origin struct {
	Hash   string   `json:"hash"`
	Tokens int      `json:"tokens"`
	Title  string   `json:"title"`
	Lines  int      `json:"lines"`
	Covers []string `json:"covers,omitempty"` // code paths this doc describes
}

// SourceKind is "local" for a folder source, "web" for anything fetched.
func (m *Manifest) SourceKind() string {
	if m.Kind == KindLocal {
		return KindLocal
	}
	return KindWeb
}

type realFile struct {
	rel  string // slash path inside the folder
	data []byte
	hash string
}

// liveFolder is a folder source as it is on disk during this command.
type liveFolder struct {
	m       *Manifest
	root    string
	data    map[string][]byte // real files by origin path
	index   map[string][]byte // rendered INDEX files, when the index was rebuilt
	written int               // INDEX files written by this command
}

// FolderRoot is the absolute folder of a folder source. A relative dir is
// relative to the project root, the folder that holds the store.
func (s *Store) FolderRoot(src *config.Source) string {
	if filepath.IsAbs(src.Dir) {
		return filepath.Clean(src.Dir)
	}
	return filepath.Join(filepath.Dir(s.Root), filepath.FromSlash(src.Dir))
}

func (s *Store) cached(name string) *liveFolder {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live[name]
}

func (s *Store) cache(name string, lf *liveFolder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live == nil {
		s.live = map[string]*liveFolder{}
	}
	s.live[name] = lf
}

func (s *Store) forget(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.live, name)
	delete(s.web, name)
}

// isWeb remembers that a source is no folder source, so the many reads of
// one command (a file per search hit, a diff, a changelog) do not each load
// and parse its whole manifest to find that out again.
func (s *Store) isWeb(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.web[name]
}

func (s *Store) setWeb(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.web == nil {
		s.web = map[string]bool{}
	}
	s.web[name] = true
}

// folder returns the live view of a folder source, or nil for a web source.
func (s *Store) folder(name string) (*liveFolder, error) {
	if lf := s.cached(name); lf != nil {
		return lf, nil
	}
	if s.isWeb(name) {
		return nil, nil
	}
	m, err := s.diskManifest(name)
	if err != nil {
		return nil, err
	}
	if m.Kind != KindLocal && m.Version != 0 {
		s.setWeb(name)
		return nil, nil
	}
	src, err := s.Config(name)
	if err != nil || !src.Folder() {
		return nil, nil
	}
	return s.refresh(src, m, false)
}

// refresh walks the folder and rebuilds the index when a file, the file list
// or the rules changed. save writes it even to a ReadOnly store.
func (s *Store) refresh(src *config.Source, disk *Manifest, save bool) (*liveFolder, error) {
	root := s.FolderRoot(src)
	files, err := walkFolder(root, src)
	if err != nil {
		return nil, err
	}
	lf := &liveFolder{root: root, data: map[string][]byte{}}
	for _, f := range files {
		lf.data[f.rel] = f.data
	}
	if disk.Kind == KindLocal && disk.Rules == rulesHash(src) && sameOrigins(disk.Origins, files) {
		lf.m = disk
		s.cache(src.Name, lf)
		return lf, nil
	}
	lf.m, lf.index = s.buildFolder(src, root, files, disk, time.Now().UTC())
	if save || !s.ReadOnly {
		if err := s.saveFolder(src.Name, lf, disk); err != nil {
			return nil, err
		}
	}
	s.cache(src.Name, lf)
	return lf, nil
}

func sameOrigins(old map[string]*Origin, files []realFile) bool {
	if len(old) != len(files) {
		return false
	}
	for _, f := range files {
		if o, ok := old[f.rel]; !ok || o.Hash != f.hash {
			return false
		}
	}
	return true
}

func rulesHash(src *config.Source) string {
	covers := make([]string, 0, len(src.Covers))
	for k, v := range src.Covers {
		covers = append(covers, k+"="+strings.Join(v, ","))
	}
	sort.Strings(covers)
	kinds := ""
	for _, k := range src.Kinds {
		kinds += k.Kind + "\x00" + k.Title + "\x00" + k.Under + "\x01"
	}
	return plan.Hash(strings.Join([]string{folderIndexer, src.Dir, fmt.Sprint(src.FileLevel, src.CollapseTokens, src.MaxTokens),
		strings.Join(src.Include, "\x00"), strings.Join(src.Ignore, "\x00"), strings.Join(covers, "\x00"), kinds, src.Changelog}, "\x02"))
}

// IsDoc reports whether a file name is a markdown doc.
func IsDoc(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown", ".mdx":
		return true
	}
	return false
}

// walkFolder reads every doc under root: markdown files, not in dot-folders
// or node_modules, not symlinks, and wanted by the include/ignore patterns.
func walkFolder(root string, src *config.Source) ([]realFile, error) {
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("source %q: folder %s not found (dir: %s in source.yaml)", src.Name, root, src.Dir)
	}
	var out []realFile
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil // an unreadable sub-folder is skipped
		}
		if p == root {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !IsDoc(name) {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !src.Wanted(rel) {
			return nil
		}
		if info, err := d.Info(); err != nil || info.Size() > maxDocBytes {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		out = append(out, realFile{rel: rel, data: data, hash: plan.Hash(string(data))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, nil
}

// ---- building the index ----

type folderIndex struct {
	path, title, parent, origin string
	level                       int
	children                    []string
	summary                     string
}

type folderBuild struct {
	s       *Store
	src     *config.Source
	root    string
	files   map[string]*FileMeta
	indexes map[string]*folderIndex
	used    map[string]map[string]bool
	origins map[string]*Origin
	warns   []string
}

func (b *folderBuild) usedIn(dir string) map[string]bool {
	u, ok := b.used[dir]
	if !ok {
		u = map[string]bool{"index": true, "_overview": true}
		b.used[dir] = u
	}
	return u
}

func uniqueName(name string, used map[string]bool) string {
	n := name
	for i := 2; used[strings.ToLower(n)]; i++ { // case-insensitive: macOS file systems
		n = fmt.Sprintf("%s-%d", name, i)
	}
	used[strings.ToLower(n)] = true
	return n
}

// dirIndex returns the INDEX path of a real folder, making it and its
// parents on first use.
func (b *folderBuild) dirIndex(dir string) string {
	ix := path.Join(dir, "INDEX.md")
	if _, ok := b.indexes[ix]; ok {
		return ix
	}
	n := &folderIndex{path: ix, title: path.Base(dir)}
	if dir == "" {
		n.title = b.src.Name
	} else {
		parent := path.Dir(dir)
		if parent == "." {
			parent = ""
		}
		n.level = strings.Count(dir, "/") + 1
		b.usedIn(parent)[strings.ToLower(path.Base(dir))] = true
		n.parent = b.dirIndex(parent)
		b.indexes[n.parent].children = append(b.indexes[n.parent].children, ix)
	}
	b.indexes[ix] = n
	return ix
}

func (b *folderBuild) entry(p string, fm *FileMeta, text, summary string) {
	fm.Hash = plan.Hash(text)
	fm.Tokens = outline.Tokens(text)
	if summary == "" {
		summary = plan.Summarize(string(mdFrontMatter.ReplaceAll([]byte(text), nil)))
	}
	fm.Summary = summary
	b.files[p] = fm
	b.indexes[fm.Parent].children = append(b.indexes[fm.Parent].children, p)
}

var mdFrontMatter = regexp.MustCompile(`(?s)\A---\r?\n.*?\r?\n---\r?\n`)

// docHeader reads the YAML header of a doc: its title, summary and the code
// paths it covers.
func docHeader(data []byte) (title, summary string, covers []string) {
	block := mdFrontMatter.Find(data)
	if block == nil {
		return "", "", nil
	}
	var h map[string]any
	body := bytes.TrimSpace(block)
	body = bytes.TrimSuffix(bytes.TrimPrefix(body, []byte("---")), []byte("---"))
	if err := yaml.Unmarshal(body, &h); err != nil {
		return "", "", nil
	}
	str := func(k string) string {
		v, _ := h[k].(string)
		return strings.Join(strings.Fields(v), " ")
	}
	title = str("title")
	if title == "" {
		title = str("name")
	}
	summary = str("description")
	if r := []rune(summary); len(r) > 140 {
		summary = string(r[:139]) + "…"
	}
	switch c := h["covers"].(type) {
	case string:
		covers = []string{c}
	case []any:
		for _, x := range c {
			if v, ok := x.(string); ok && strings.TrimSpace(v) != "" {
				covers = append(covers, strings.TrimSpace(v))
			}
		}
	}
	return title, summary, covers
}

// lineOffsets returns the byte offset at which each line starts, and the
// number of lines.
func lineOffsets(data []byte) []int {
	offs := []int{0}
	for i, c := range data {
		if c == '\n' && i+1 < len(data) {
			offs = append(offs, i+1)
		}
	}
	if len(data) == 0 {
		return nil
	}
	return offs
}

// sliceLines returns lines from..to (1-based, inclusive) exactly as they are.
func sliceLines(data []byte, from, to int) []byte {
	offs := lineOffsets(data)
	if from < 1 {
		from = 1
	}
	if to > len(offs) {
		to = len(offs)
	}
	if from > to {
		return nil
	}
	end := len(data)
	if to < len(offs) {
		end = offs[to]
	}
	return data[offs[from-1]:end]
}

func (b *folderBuild) coversFor(rel string, own []string) []string {
	if len(own) > 0 {
		return own
	}
	keys := make([]string, 0, len(b.src.Covers))
	for k := range b.src.Covers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		if config.Match(k, rel) {
			for _, p := range b.src.Covers[k] {
				if !contains(out, p) {
					out = append(out, p)
				}
			}
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (b *folderBuild) addFile(f realFile) {
	dir := path.Dir(f.rel)
	if dir == "." {
		dir = ""
	}
	parent := b.dirIndex(dir)
	stem := strings.TrimSuffix(path.Base(f.rel), path.Ext(f.rel))
	name := uniqueName(stem, b.usedIn(dir))
	text := string(f.data)
	total := len(lineOffsets(f.data))
	title, summary, covers := docHeader(f.data)
	doc, err := parse.Markdown{}.Parse(&fetch.Raw{URL: "file://" + filepath.Join(b.root, filepath.FromSlash(f.rel)), Body: f.data}, b.src)
	var root *outline.Node
	if err == nil {
		root = doc.Root
		switch {
		case title != "":
		case doc.TitleInContent:
			title = doc.Title
		case len(root.Children) == 1:
			title = root.Children[0].Title
		}
	}
	if title == "" {
		title = stem
	}
	tokens := outline.Tokens(text)
	b.origins[f.rel] = &Origin{Hash: f.hash, Tokens: tokens, Title: title, Lines: total, Covers: b.coversFor(f.rel, covers)}
	if total == 0 {
		total = 1
	}
	if root == nil || b.whole(root, tokens) {
		if tokens > b.src.MaxTokens {
			b.warns = append(b.warns, fmt.Sprintf("%s: %d tokens and no headings to split on", f.rel, tokens))
		}
		b.entry(path.Join(dir, name+".md"), &FileMeta{Title: title, Kind: "doc", Source: f.rel, Parent: parent,
			Origin: f.rel, From: 1, To: total}, text, summary)
		return
	}
	vdir := path.Join(dir, name+".md")
	ix := path.Join(vdir, "INDEX.md")
	b.indexes[ix] = &folderIndex{path: ix, title: title, parent: parent, origin: f.rel, level: b.indexes[parent].level + 1, summary: summary}
	b.indexes[parent].children = append(b.indexes[parent].children, ix)
	b.split(root, f, title, vdir, ix, 1, total)
}

// whole says a file stays one entry: nothing to split on, or small enough.
func (b *folderBuild) whole(root *outline.Node, tokens int) bool {
	if len(root.Children) == 0 || (len(root.Children) == 1 && len(root.Children[0].Children) == 0) {
		return true
	}
	if tokens > b.src.MaxTokens || b.src.FileLevel > 0 {
		return false
	}
	return tokens <= b.src.CollapseTokens
}

// asFile is plan's rule for a section: one entry, or split further.
func (b *folderBuild) asFile(n *outline.Node, tokens int) bool {
	if len(n.Children) == 0 {
		return true
	}
	if tokens > b.src.MaxTokens {
		return false
	}
	if b.src.FileLevel > 0 {
		return n.Level >= b.src.FileLevel
	}
	return tokens <= b.src.CollapseTokens
}

func hasText(b []byte) bool { return len(bytes.TrimSpace(b)) > 0 }

func sourceOf(origin, anchor string) string {
	if anchor == "" {
		return origin
	}
	return origin + "#" + anchor
}

// split turns the sections under n into entries. Lines start..end belong to
// n; every one of them lands in exactly one entry.
func (b *folderBuild) split(n *outline.Node, f realFile, title, vdir, ix string, start, end int) {
	kids := n.Children
	first := kids[0].Line
	cstart := start
	if first > start {
		if own := sliceLines(f.data, start, first-1); hasText(own) {
			b.entry(path.Join(vdir, "_overview.md"), &FileMeta{Title: title, Kind: "overview", Anchor: n.Anchor,
				Source: sourceOf(f.rel, n.Anchor), Parent: ix, Origin: f.rel, From: start, To: first - 1}, string(own), b.indexes[ix].summary)
			cstart = first
		}
	}
	used := b.usedIn(vdir)
	for i, c := range kids {
		from, to := c.Line, end
		if i == 0 {
			from = cstart
		}
		if i < len(kids)-1 {
			to = kids[i+1].Line - 1
		}
		text := sliceLines(f.data, from, to)
		if b.asFile(c, outline.Tokens(string(text))) {
			slug := uniqueName(outline.Slug(c.Title), used)
			b.entry(path.Join(vdir, slug+".md"), &FileMeta{Title: c.Title, Kind: b.src.KindOf(c.Title, title), Anchor: c.Anchor,
				Source: sourceOf(f.rel, c.Anchor), Parent: ix, Origin: f.rel, From: from, To: to}, string(text), "")
			continue
		}
		sub := path.Join(vdir, uniqueName(strings.ToLower(outline.Slug(c.Title)), used))
		six := path.Join(sub, "INDEX.md")
		b.indexes[six] = &folderIndex{path: six, title: c.Title, parent: ix, origin: f.rel, level: b.indexes[ix].level + 1}
		b.indexes[ix].children = append(b.indexes[ix].children, six)
		b.split(c, f, c.Title, sub, six, from, to)
	}
}

func tokLabel(n int) string {
	switch {
	case n >= 10000:
		return fmt.Sprintf("%dk tok", (n+500)/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk tok", float64(n)/1000)
	default:
		return fmt.Sprintf("%d tok", n)
	}
}

// link is the path from an INDEX file in the store to a real file: relative
// for a folder inside the project, absolute for one outside it.
func (b *folderBuild) link(ix, origin string) string {
	to := filepath.Join(b.root, filepath.FromSlash(origin))
	if !filepath.IsAbs(b.src.Dir) {
		from := filepath.Join(b.s.Dir(b.src.Name), filepath.FromSlash(path.Dir(ix)))
		if rel, err := filepath.Rel(from, to); err == nil {
			to = rel
		}
	}
	return strings.ReplaceAll(filepath.ToSlash(to), " ", "%20")
}

// fillIndexes writes every INDEX body, deepest first so totals add up.
func (b *folderBuild) fillIndexes() map[string][]byte {
	list := make([]*folderIndex, 0, len(b.indexes))
	for _, ix := range b.indexes {
		list = append(list, ix)
	}
	sort.Slice(list, func(i, j int) bool {
		di, dj := strings.Count(list[i].path, "/"), strings.Count(list[j].path, "/")
		if di != dj {
			return di > dj
		}
		return list[i].path < list[j].path
	})
	totals := map[string]int{}
	out := map[string][]byte{}
	for _, ix := range list {
		dir := path.Dir(ix.path)
		if dir == "." {
			dir = ""
		}
		kids := ix.children
		if ix.origin == "" { // a real folder: sub-folders first, then files by name
			sort.SliceStable(kids, func(i, j int) bool {
				fi, fj := b.indexes[kids[i]] != nil && b.indexes[kids[i]].origin == "", b.indexes[kids[j]] != nil && b.indexes[kids[j]].origin == ""
				if fi != fj {
					return fi
				}
				return strings.ToLower(kids[i]) < strings.ToLower(kids[j])
			})
		}
		var lines []string
		total := 0
		for _, c := range kids {
			if sub, ok := b.indexes[c]; ok {
				rel, _ := filepath.Rel(filepath.FromSlash(dir), filepath.FromSlash(c))
				label := "folder"
				if sub.origin != "" {
					label = "doc in sections"
				}
				lines = append(lines, fmt.Sprintf("- [%s/](%s) %s · %d items · %s — %s",
					sub.title, filepath.ToSlash(rel), label, len(sub.children), tokLabel(totals[c]), sub.summary))
				total += totals[c]
				continue
			}
			fm := b.files[c]
			name := fm.Title
			if fm.Kind == "overview" {
				name = "_overview"
				if ix.summary == "" {
					ix.summary = fm.Summary
				}
			}
			if ix.origin != "" {
				// Sections of one file: the file is linked once, in the header.
				lines = append(lines, fmt.Sprintf("- %s · %s · %s · lines %d-%d — %s",
					name, fm.Kind, tokLabel(fm.Tokens), fm.From, fm.To, fm.Summary))
			} else {
				lines = append(lines, fmt.Sprintf("- [%s](%s) %s · %s · lines %d-%d — %s",
					name, b.link(ix.path, fm.Origin), fm.Kind, tokLabel(fm.Tokens), fm.From, fm.To, fm.Summary))
			}
			total += fm.Tokens
		}
		totals[ix.path] = total
		if ix.summary == "" {
			ix.summary = fmt.Sprintf("%d entries", len(kids))
		}
		src := filepath.ToSlash(b.src.Dir)
		shown := src
		if ix.origin != "" {
			src = ix.origin
			shown = fmt.Sprintf("[%s](%s)", ix.origin, b.link(ix.path, ix.origin))
		} else if dir != "" {
			src = path.Join(src, dir)
			shown = src
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "> %d items · %s total · source: %s\n", len(kids), tokLabel(total), shown)
		if ix.parent != "" {
			up, _ := filepath.Rel(filepath.FromSlash(dir), filepath.FromSlash(ix.parent))
			fmt.Fprintf(&sb, "> up: [INDEX.md](%s)\n", filepath.ToSlash(up))
			if ix.origin != "" {
				fmt.Fprintf(&sb, "> Sections of one file: read the lines given, or `docli show %s %s/<section>`.\n", b.src.Name, dir)
			}
		} else {
			fmt.Fprintf(&sb, "> A local folder, indexed in place: links open the real files. `docli show %s <title or path>` prints one entry.\n", b.src.Name)
		}
		sb.WriteString("\n")
		sb.WriteString(strings.Join(lines, "\n"))
		body := sb.String()
		fm := &FileMeta{Title: ix.title, Kind: "index", Source: src, Parent: ix.parent, Hash: plan.Hash(body),
			Tokens: outline.Tokens(body) + outline.Tokens(ix.title) + 2, Summary: ix.summary, Index: true, Origin: ix.origin}
		b.files[ix.path] = fm
		out[ix.path] = Render(Header{Title: fm.Title, Kind: fm.Kind, Source: fm.Source, Path: ix.path, Parent: fm.Parent,
			Items: len(kids), Hash: fm.Hash, Tokens: fm.Tokens}, body)
	}
	return out
}

func (s *Store) buildFolder(src *config.Source, root string, files []realFile, old *Manifest, now time.Time) (*Manifest, map[string][]byte) {
	b := &folderBuild{s: s, src: src, root: root, files: map[string]*FileMeta{},
		indexes: map[string]*folderIndex{}, used: map[string]map[string]bool{}, origins: map[string]*Origin{}}
	b.dirIndex("")
	for _, f := range files {
		b.addFile(f)
	}
	index := b.fillIndexes()
	hashes := make([]string, 0, len(files))
	for _, f := range files {
		hashes = append(hashes, f.rel+"\x00"+f.hash)
	}
	m := &Manifest{Name: src.Name, URL: root, Title: "local folder " + filepath.ToSlash(src.Dir), Version: old.Version + 1, SyncedAt: now,
		Parser: "folder", Fingerprint: plan.Hash(strings.Join(hashes, "\x01")), Files: b.files,
		Kind: KindLocal, Rules: rulesHash(src), Origins: b.origins, Warnings: b.warns}
	for p, f := range m.Files {
		f.Version = m.Version
		if prev, ok := old.Files[p]; ok && prev.Hash == f.Hash && prev.Version > 0 {
			f.Version = prev.Version
		}
	}
	return m, index
}

// saveFolder writes the index: the INDEX.md maps and the manifest. Doc text
// is never written.
func (s *Store) saveFolder(name string, lf *liveFolder, old *Manifest) error {
	dir := s.Dir(name)
	for p, data := range lf.index {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if cur, err := os.ReadFile(full); err == nil && bytes.Equal(cur, data) {
			continue
		}
		if err := writeFile(full, data); err != nil {
			return err
		}
		lf.written++
	}
	for p, f := range old.Files {
		if _, ok := lf.index[p]; ok || !f.Index {
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		pruneEmpty(filepath.Dir(full), dir)
	}
	if err := writeJSON(s.meta(name, "manifest.json"), lf.m); err != nil {
		return err
	}
	return s.WriteRootIndex()
}

// folderChanges lists the real files added, changed and removed between two
// indexes.
func folderChanges(name string, old, cur map[string]*Origin) *Result {
	res := &Result{Source: name, Added: []string{}, Modified: []string{}, Removed: []string{}}
	for p, o := range cur {
		switch prev, ok := old[p]; {
		case !ok:
			res.Added = append(res.Added, p)
		case prev.Hash != o.Hash:
			res.Modified = append(res.Modified, p)
		}
	}
	for p := range old {
		if _, ok := cur[p]; !ok {
			res.Removed = append(res.Removed, p)
		}
	}
	sort.Strings(res.Added)
	sort.Strings(res.Modified)
	sort.Strings(res.Removed)
	res.Changed = len(res.Added)+len(res.Modified)+len(res.Removed) > 0
	return res
}

// Reindex rebuilds and saves the index of a folder source (add, sync and
// --latest), and reports which real files were added, changed or removed
// since the saved index.
func (s *Store) Reindex(src *config.Source) (*Result, []string, error) {
	disk, err := s.diskManifest(src.Name)
	if err != nil {
		return nil, nil, err
	}
	s.forget(src.Name)
	lf, err := s.refresh(src, disk, true)
	if err != nil {
		return nil, nil, err
	}
	res := folderChanges(src.Name, disk.Origins, lf.m.Origins)
	res.Version, res.Written = lf.m.Version, lf.written
	res.Files, res.Tokens = lf.m.Counts()
	return res, lf.m.Warnings, nil
}

// FolderChanges compares a folder source's saved index with the files as
// they are now. It writes nothing.
func (s *Store) FolderChanges(name string) (*Result, error) {
	src, err := s.Config(name)
	if err != nil {
		return nil, err
	}
	disk, err := s.diskManifest(name)
	if err != nil {
		return nil, err
	}
	files, err := walkFolder(s.FolderRoot(src), src)
	if err != nil {
		return nil, err
	}
	cur := map[string]*Origin{}
	for _, f := range files {
		cur[f.rel] = &Origin{Hash: f.hash}
	}
	res := folderChanges(name, disk.Origins, cur)
	res.Version, res.Files = disk.Version, len(files)
	return res, nil
}

// PreviewFolder indexes a folder source in memory and writes nothing.
func (s *Store) PreviewFolder(src *config.Source) (*Manifest, error) {
	root := s.FolderRoot(src)
	files, err := walkFolder(root, src)
	if err != nil {
		return nil, err
	}
	m, _ := s.buildFolder(src, root, files, &Manifest{Files: map[string]*FileMeta{}}, time.Now().UTC())
	return m, nil
}

// readFolderFile serves one entry of a folder source: an INDEX map, or the
// lines of the real file with docli's header on top.
func (s *Store) readFolderFile(name string, lf *liveFolder, rel string) ([]byte, error) {
	fm, ok := lf.m.Files[rel]
	if !ok {
		return nil, fmt.Errorf("%s/%s: %w", name, rel, fs.ErrNotExist)
	}
	if fm.Index {
		if data, ok := lf.index[rel]; ok {
			return data, nil
		}
		return os.ReadFile(filepath.Join(s.Dir(name), filepath.FromSlash(rel)))
	}
	text := sliceLines(lf.data[fm.Origin], fm.From, fm.To)
	var buf bytes.Buffer
	buf.WriteString("---\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	_ = enc.Encode(Header{Title: fm.Title, Kind: fm.Kind, Source: fm.Source, Path: rel, Parent: fm.Parent,
		Hash: fm.Hash, Tokens: fm.Tokens, Origin: fm.Origin, Lines: fmt.Sprintf("%d-%d", fm.From, fm.To)})
	_ = enc.Close()
	buf.WriteString("---\n\n")
	buf.Write(text)
	return buf.Bytes(), nil
}

// Local describes an entry of a folder source: the real file it comes from
// and its text exactly as on disk. ok is false for web sources and INDEX maps.
func (s *Store) Local(name, rel string) (file string, fm *FileMeta, text []byte, ok bool) {
	lf, err := s.folder(name)
	if err != nil || lf == nil {
		return "", nil, nil, false
	}
	fm, found := lf.m.Files[rel]
	if !found || fm.Index || fm.Origin == "" {
		return "", nil, nil, false
	}
	return filepath.Join(lf.root, filepath.FromSlash(fm.Origin)), fm, sliceLines(lf.data[fm.Origin], fm.From, fm.To), true
}
