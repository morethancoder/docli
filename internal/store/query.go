package store

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aymanbagabas/go-udiff"
)

// ---- changelog ----

// Change is one dated entry of a source's changelog.
type Change struct {
	Date  string   `json:"date"` // YYYY-MM-DD
	Title string   `json:"title"`
	Path  string   `json:"path"`
	Items []string `json:"items"`
}

var dateLayouts = []string{"January 2, 2006", "Jan 2, 2006", "2006-01-02", "2 January 2006", "January 2006"}

// ParseDate reads the date forms docs use in changelog headings.
func ParseDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

var mdLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

// UpdateChangelog reads the changelog-entry files of a source and merges
// them into .meta/changelog.json. Entries are kept across syncs, so history
// grows even when the page only shows recent changes.
func (s *Store) UpdateChangelog(name string) ([]Change, error) {
	m, err := s.Manifest(name)
	if err != nil {
		return nil, err
	}
	have, err := s.Changelog(name)
	if err != nil {
		return nil, err
	}
	byDate := map[string]Change{}
	for _, c := range have {
		byDate[c.Date+"|"+c.Title] = c
	}
	for p, f := range m.Files {
		if f.Kind != "changelog-entry" {
			continue
		}
		t, ok := ParseDate(f.Title)
		if !ok {
			continue
		}
		data, err := s.ReadFile(name, p)
		if err != nil {
			return nil, err
		}
		_, body, _ := SplitFile(data)
		c := Change{Date: t.Format("2006-01-02"), Title: f.Title, Path: p, Items: listItems(body)}
		byDate[c.Date+"|"+c.Title] = c
	}
	out := make([]Change, 0, len(byDate))
	for _, c := range byDate {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date > out[j].Date })
	return out, writeJSON(s.meta(name, "changelog.json"), out)
}

// Changelog returns the saved changelog, newest first.
func (s *Store) Changelog(name string) ([]Change, error) {
	var out []Change
	if err := readJSON(s.meta(name, "changelog.json"), &out); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return out, nil
}

// listItems returns the top-level list items of markdown as plain text.
func listItems(body string) []string {
	var items []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, "* ") {
			if len(items) > 0 && strings.HasPrefix(line, "  ") && strings.TrimSpace(line) != "" {
				items[len(items)-1] += " " + strings.TrimSpace(mdLink.ReplaceAllString(line, "$1"))
			}
			continue
		}
		items = append(items, strings.TrimSpace(mdLink.ReplaceAllString(line[2:], "$1")))
	}
	return items
}

// ---- find ----

// Hit is a stored file that matches a lookup.
type Hit struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Tokens int    `json:"tokens"`
	Origin string `json:"origin,omitempty"` // folder sources: the real file
}

// ErrNotFound is returned when nothing matches.
var ErrNotFound = errors.New("not found")

// NotFoundError is ErrNotFound with the sections whose titles come closest
// to the reference, so one retry is enough.
type NotFoundError struct {
	Ref         string
	Suggestions []Hit
}

func (e *NotFoundError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%v: %q", ErrNotFound, e.Ref)
	if len(e.Suggestions) > 0 {
		b.WriteString(", did you mean:")
		for _, h := range e.Suggestions {
			fmt.Fprintf(&b, "\n  %s/%s  (%s)", h.Source, strings.TrimSuffix(h.Path, ".md"), h.Title)
		}
	}
	return b.String()
}

func (e *NotFoundError) Unwrap() error { return ErrNotFound }

// AmbiguousError lists the candidates when a lookup matches more than one
// file equally well.
type AmbiguousError struct{ Hits []Hit }

func (e *AmbiguousError) Error() string {
	var b strings.Builder
	b.WriteString("more than one match, name one of:")
	for _, h := range e.Hits {
		fmt.Fprintf(&b, "\n  %s/%s", h.Source, h.Path)
	}
	return b.String()
}

// Find resolves a reference to one file. A reference can be a path
// ("available-methods/sendMessage.md", with or without .md, with or without
// the source prefix), a folder (gives its INDEX.md), or a section title
// ("sendMessage", "Recent changes"). source limits the search when set.
func (s *Store) Find(ref, source string) (Hit, error) {
	if source != "" {
		if !s.Has(source) {
			return Hit{}, fmt.Errorf("no source named %q", source)
		}
		return s.find(strings.Trim(strings.TrimSpace(ref), "/"), []string{source})
	}
	names, err := s.Sources()
	if err != nil {
		return Hit{}, err
	}
	return s.FindIn(ref, names)
}

// FindIn is Find over the given sources only. A "<source>/" prefix, or a
// bare source name, is understood when that source is one of names.
func (s *Store) FindIn(ref string, names []string) (Hit, error) {
	ref = strings.Trim(strings.TrimSpace(ref), "/")
	if src, rest, ok := strings.Cut(ref, "/"); ok && slices.Contains(names, src) {
		return s.find(rest, []string{src})
	}
	if slices.Contains(names, ref) {
		return s.find("", []string{ref})
	}
	return s.find(ref, names)
}

func (s *Store) find(ref string, names []string) (Hit, error) {
	// Tiers: exact path, folder path + section title, exact title,
	// case-insensitive title, path suffix, title that starts with the words.
	tiers := make([][]Hit, 6)
	var near []scored // titles close to the ref, for the not-found hint
	// "deploy.md/The model": a section named by its title under its folder
	// or file, the way an INDEX lists it (the slug is never printed).
	head, tail := "", ""
	if i := strings.LastIndex(ref, "/"); i > 0 {
		head, tail = ref[:i], ref[i+1:]
	}
	for _, n := range names {
		m, err := s.Manifest(n)
		if err != nil {
			return Hit{}, err
		}
		for p, f := range m.Files {
			h := Hit{Source: n, Path: p, Title: f.Title, Kind: f.Kind, Tokens: f.Tokens, Origin: f.Origin}
			bare := strings.TrimSuffix(p, ".md")
			dir := strings.TrimSuffix(p, "/INDEX.md")
			// A folder source keeps a split file's sections under "<file>.md/":
			// the real path, and the path without ".md", name them too.
			local := f.Origin != "" && ref != "" &&
				(strings.ReplaceAll(bare, ".md/", "/") == ref || (f.Index && strings.TrimSuffix(dir, ".md") == ref) || (f.Kind == "doc" && f.Origin == ref))
			switch {
			case ref == "" && p == "INDEX.md",
				p == ref, bare == ref, f.Index && dir == ref, local:
				tiers[0] = append(tiers[0], h)
			case ref != "" && (strings.EqualFold(p, ref) || strings.EqualFold(bare, ref) || (f.Index && strings.EqualFold(dir, ref))):
				// "auth/bans" for "auth/Bans.md": a slug keeps its heading's case.
				tiers[1] = append(tiers[1], h)
			case f.Kind == "overview":
				continue // shares its folder's title; the folder INDEX wins
			case tail != "" && !f.Index && strings.EqualFold(f.Title, tail) && underRef(path.Dir(p), head):
				tiers[1] = append(tiers[1], h)
			case f.Title == ref:
				tiers[2] = append(tiers[2], h)
			case strings.EqualFold(f.Title, ref):
				tiers[3] = append(tiers[3], h)
			case ref != "" && (strings.HasSuffix(bare, "/"+ref) || strings.EqualFold(path.Base(bare), ref)):
				tiers[4] = append(tiers[4], h)
			case f.Index:
				continue
			case tail != "" && underRef(path.Dir(p), head):
				// "deploy.md/Traps" for "Traps (each one was a real incident)".
				if titlePrefix(f.Title, tail) {
					tiers[5] = append(tiers[5], h)
				} else {
					n, d := closeness(f.Title, tail)
					near = append(near, scored{h, n, d})
				}
			case ref != "" && tail == "":
				if titlePrefix(f.Title, ref) {
					tiers[5] = append(tiers[5], h)
				} else if n, d := closeness(f.Title, ref); n > 0 {
					near = append(near, scored{h, n, d})
				}
			}
		}
	}
	for _, t := range tiers {
		if len(t) == 1 {
			return t[0], nil
		}
		if len(t) > 1 {
			sort.Slice(t, func(i, j int) bool { return t[i].Source+t[i].Path < t[j].Source+t[j].Path })
			return Hit{}, &AmbiguousError{Hits: t}
		}
	}
	sort.SliceStable(near, func(i, j int) bool {
		if near[i].n != near[j].n {
			return near[i].n > near[j].n
		}
		if near[i].d != near[j].d {
			return near[i].d < near[j].d
		}
		return near[i].h.Source+near[i].h.Path < near[j].h.Source+near[j].h.Path
	})
	e := &NotFoundError{Ref: ref}
	for i := 0; i < len(near) && i < 5; i++ {
		e.Suggestions = append(e.Suggestions, near[i].h)
	}
	return Hit{}, e
}

type scored struct {
	h Hit
	n int // words of the ref the title has, typos allowed
	d int // letters to change to turn the ref's words into the title's
}

// titlePrefix reports whether title starts with the words of ref, ending at
// a word edge: "Traps" names "Traps (each one was a real incident)" but not
// "Trapsetting".
func titlePrefix(title, ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" || len(title) <= len(ref) || !strings.EqualFold(title[:len(ref)], ref) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(title[len(ref):])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// closeness counts the words of ref that a word of title starts with, or
// matches with a typo or two, and sums the letters each ref word is from its
// closest title word ("rolback" is 1 from "rollback"). Under a named file
// every section is a candidate; elsewhere only a title that shares a word is.
func closeness(title, ref string) (n, dist int) {
	split := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	tw := split(title)
	for _, w := range split(ref) {
		best, hit := len([]rune(w)), false
		for _, t := range tw {
			if strings.HasPrefix(t, w) || strings.HasPrefix(w, t) {
				best, hit = 0, true
				break
			}
			d := editDistance(w, t)
			best = min(best, d)
			if d <= max(1, len([]rune(w))/4) {
				hit = true
			}
		}
		if hit {
			n++
		}
		dist += best
	}
	return n, dist
}

// editDistance is the Levenshtein distance between a and b, in runes.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// underRef reports whether dir, the folder of a stored file, is the folder a
// reference names: the path itself, without the ".md" a folder source keeps
// on a split file's folder, or its last parts ("deploy.md" for
// "guides/deploy.md").
func underRef(dir, head string) bool {
	for _, d := range []string{dir, strings.TrimSuffix(strings.ReplaceAll(dir, ".md/", "/"), ".md")} {
		if strings.EqualFold(d, head) || strings.HasSuffix(strings.ToLower(d), "/"+strings.ToLower(head)) {
			return true
		}
	}
	return false
}

// ---- search ----

// Match is a search result.
type Match struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Tokens int    `json:"tokens"`
	By     string `json:"match"` // "name", "content" (the phrase), or "words" (some of the words, apart)
	// Words are the query words a "words" hit has, in query order.
	Words   []string `json:"words,omitempty"`
	Line    int      `json:"line,omitempty"`
	Snippet string   `json:"snippet,omitempty"`
	More    []Line   `json:"more,omitempty"`   // further matching lines of the same file
	Origin  string   `json:"origin,omitempty"` // folder sources: the real file; line counts in it
	score   int
	weight  float64 // "words" hits: how many of the words, and how rare (higher is better)
	count   int     // matching lines, to order hits of the same rank
}

// Search finds files whose name or title matches, then files whose text
// contains the query (case-insensitive), then, for a query of several words,
// files that have at least two of the words. Name matches rank first.
func (s *Store) Search(query, source string, limit int) ([]Match, error) {
	names, err := s.Sources()
	if err != nil {
		return nil, err
	}
	if source != "" {
		if !s.Has(source) {
			return nil, fmt.Errorf("no source named %q", source)
		}
		names = []string{source}
	}
	return s.SearchIn(query, names, limit)
}

// candidate is a file with no name or phrase hit, kept until every file is
// read: how rare a word is decides the order of the "words" hits.
type candidate struct {
	base  Match
	title string // lower-case title and path
	body  string
	shift int // lines above body in the real file
}

// SearchIn is Search over the given sources only.
func (s *Store) SearchIn(query string, names []string, limit int) ([]Match, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, errors.New("empty query")
	}
	sq, words := squash(q), strings.Fields(q)
	terms := queryTerms(words)
	phrases := titlePhrases(words)
	var out []Match
	var cands []candidate
	files, df, phrase := 0, make([]int, len(terms)), false
	for _, n := range names {
		// One manifest read per source: ReadFile and Local would load it
		// again for every file of a web source.
		lf, err := s.folder(n)
		if err != nil {
			return nil, err
		}
		var m *Manifest
		if lf != nil {
			m = lf.m
		} else if m, err = s.diskManifest(n); err != nil {
			return nil, err
		}
		paths := make([]string, 0, len(m.Files))
		for p := range m.Files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			f := m.Files[p]
			if f.Index {
				continue
			}
			// The text to search, and the lines above it in the file a hit's
			// line number counts in (so it matches grep -n on that file).
			var body string
			var above int
			if lf != nil && f.Origin != "" {
				body, above = string(sliceLines(lf.data[f.Origin], f.From, f.To)), f.From-1
			} else {
				var data []byte
				if lf != nil {
					data, err = s.readFolderFile(n, lf, p)
				} else {
					data, err = os.ReadFile(filepath.Join(s.Dir(n), filepath.FromSlash(p)))
				}
				if err != nil {
					continue
				}
				_, body, _ = SplitFile(data)
				if head := strings.Index(string(data), body); head >= 0 {
					above = strings.Count(string(data[:head]), "\n")
				}
			}
			base := Match{Source: n, Path: p, Title: f.Title, Kind: f.Kind, Tokens: f.Tokens, Origin: f.Origin}
			t := strings.ToLower(f.Title)
			st := squash(t)
			lower := strings.ToLower(body)
			titled := t + "\n" + strings.ToLower(p)
			files++
			for i, w := range terms {
				if strings.Contains(lower, w) || strings.Contains(titled, w) {
					df[i]++
				}
			}
			switch {
			case t == q || st == sq:
				base.By, base.score = "name", 0
			case strings.HasPrefix(st, sq):
				base.By, base.score = "name", 10
			case strings.Contains(st, sq) || strings.Contains(squash(strings.ToLower(p)), sq):
				base.By, base.score = "name", 20
			case slices.ContainsFunc(phrases, func(ph string) bool { return strings.Contains(st, ph) }):
				// Part of the query is the title's own wording ("bot to bot
				// messages" for "Bot-to-Bot Communication").
				base.By, base.score = "name", 22
			}
			if base.By != "" {
				out = append(out, base)
				continue
			}
			if c, ok := phraseMatch(base, body, lower, q, words); ok {
				c.shift(above)
				out = append(out, c)
				phrase = true
				continue
			}
			if len(terms) > 1 {
				cands = append(cands, candidate{base: base, title: titled, body: body, shift: above})
			}
		}
	}
	// Words are matched by their stems and reported as they were typed.
	typed := map[string]string{}
	for _, w := range words {
		w = strings.TrimFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if _, ok := typed[stem(w)]; !ok {
			typed[stem(w)] = w
		}
	}
	for _, m := range wordHits(cands, terms, df, files, phrase) {
		for i, w := range m.Words {
			if t, ok := typed[w]; ok {
				m.Words[i] = t
			}
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score < out[j].score
		}
		if out[i].weight != out[j].weight {
			return out[i].weight > out[j].weight
		}
		return out[i].count > out[j].count
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// titlePhrases are the runs of two or more neighbouring query words, joined
// ("bottobot" from "bot to bot messages"). A title that holds one is about
// the query even when the whole query is not in it. Runs under 7 letters are
// left out: they are in too many titles.
func titlePhrases(words []string) []string {
	var out []string
	for i := range words {
		for j := i + 2; j <= len(words); j++ {
			if i == 0 && j == len(words) {
				continue // the whole query: the name tiers above
			}
			if ph := squash(strings.Join(words[i:j], "")); len(ph) >= 7 {
				out = append(out, ph)
			}
		}
	}
	return out
}

// fillers are the words of a question that say nothing about its subject.
// They are in nearly every file, so they must not count as matched words.
var fillers = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true, "into": true, "that": true, "this": true,
	"how": true, "what": true, "why": true, "when": true, "where": true, "which": true, "who": true,
	"does": true, "can": true, "could": true, "should": true, "would": true, "will": true,
	"are": true, "was": true, "were": true, "has": true, "have": true, "not": true, "but": true,
	"after": true, "before": true, "then": true, "there": true, "any": true, "you": true, "your": true,
}

// queryTerms are the distinct words of a query for matching word by word:
// without the punctuation around them ("deploy?"), and without fillers and
// words under 3 letters unless that leaves fewer than two.
func queryTerms(words []string) []string {
	var all, terms []string
	for _, w := range words {
		w = strings.TrimFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if w == "" || slices.Contains(all, w) {
			continue
		}
		all = append(all, w)
		if len([]rune(w)) >= 3 && !fillers[w] {
			if s := stem(w); !slices.Contains(terms, s) {
				terms = append(terms, s)
			}
		}
	}
	if len(terms) < minWords {
		return all
	}
	return terms
}

// shift moves a hit's line numbers down by n lines (the lines above the
// text that was searched).
func (m *Match) shift(n int) {
	m.Line += n
	for i := range m.More {
		m.More[i].Line += n
	}
}

// squash drops spaces, underscores and dashes, so "reply markup" matches
// editMessageReplyMarkup and reply_markup.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '_' || r == '-' {
			return -1
		}
		return r
	}, s)
}

// Line is one more matching line of a file.
type Line struct {
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

// moreLines is how many matching lines a hit shows after the first.
const moreLines = 2

// Ranks of a hit; lower is better. Within a rank, the file with more
// matching lines comes first; "words" hits go by weight first.
const (
	rankField   = 5  // the query is the name in a table row: a field of a type, a parameter of a method
	rankHeading = 25 // the phrase is in a heading of the file
	rankPhrase  = 30 // the phrase is on one line
	rankWords   = 40 // some of the words are in the file, not together
)

// Weights of a word in a "words" hit, times how rare the word is.
const (
	inTitle   = 3.0 // in the title or path
	inHeading = 2.0 // in a heading of the file
	inField   = 2.5 // the name in a table row (a field or parameter)
	inText    = 1.0
	// minWords is how many of the query's words a "words" hit must have:
	// one common word alone ("import") says nothing about the query.
	minWords = 2
	// keepShare drops "words" hits that have under this share of what the
	// best hit has, so a long query does not list every file with two
	// common words.
	keepShare = 0.5
)

// fieldName is the first cell of a markdown table row without its markup,
// in lower case: the name of a field or parameter ("|`chat_id`|Integer|…").
// It is empty for any other line and for a header or rule row.
func fieldName(line string) string {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "|") {
		return ""
	}
	cell, _, ok := strings.Cut(t[1:], "|")
	if !ok {
		return ""
	}
	cell = strings.Trim(strings.TrimSpace(cell), "`*_ ")
	if strings.Trim(cell, "-: ") == "" {
		return ""
	}
	return strings.ToLower(cell)
}

// fieldFirst puts the table rows named by the query before the other
// matching lines of a hit, so the snippet is the field's own row.
func fieldFirst(m *Match, lines []string, off int, q string) bool {
	var rows []Line
	for i, line := range lines {
		if fieldName(line) == q {
			rows = append(rows, Line{Line: i + 1 + off, Snippet: snippet(line, strings.Index(strings.ToLower(line), q), len(q))})
		}
	}
	if len(rows) == 0 {
		return false
	}
	all := rows
	for _, l := range append([]Line{{Line: m.Line, Snippet: m.Snippet}}, m.More...) {
		if l.Line != 0 && !slices.ContainsFunc(rows, func(r Line) bool { return r.Line == l.Line }) {
			all = append(all, l)
		}
	}
	all = all[:min(len(all), 1+moreLines)]
	m.Line, m.Snippet, m.More = all[0].Line, all[0].Snippet, nil
	if len(all) > 1 {
		m.More = all[1:]
	}
	return true
}

// collect lists the lines of a body that find accepts as one hit: the first
// line, up to moreLines further ones, and the count of all of them. It also
// says whether one of them is a heading (outside code).
func collect(base Match, lines []string, find func(lower string) (at, size int)) (m Match, heading bool) {
	m = base
	inCode := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
		}
		j, n := find(strings.ToLower(line))
		if j < 0 {
			continue
		}
		m.count++
		if !inCode && strings.HasPrefix(trimmed, "#") {
			heading = true
		}
		switch {
		case m.count == 1:
			m.Line, m.Snippet = i+1, snippet(line, j, n)
		case m.count <= 1+moreLines:
			m.More = append(m.More, Line{Line: i + 1, Snippet: snippet(line, j, n)})
		}
	}
	return m, heading
}

// phraseMatch finds the query in a body: the phrase, or its joined form
// (reply_markup, replyMarkup for "reply markup"), on one line. lower is the
// body in lower case.
func phraseMatch(base Match, body, lower, q string, words []string) (Match, bool) {
	find := func(l string) (int, int) { return strings.Index(l, q), len(q) }
	if !strings.Contains(lower, q) {
		if len(words) < 2 {
			return Match{}, false
		}
		for _, w := range words {
			if !strings.Contains(lower, w) {
				return Match{}, false
			}
		}
		find = func(l string) (int, int) {
			for _, sep := range []string{"_", "-", ""} {
				if k := strings.Index(l, strings.Join(words, sep)); k >= 0 {
					return k, len(strings.Join(words, sep))
				}
			}
			return -1, 0
		}
	}
	lines := strings.Split(body, "\n")
	m, heading := collect(base, lines, find)
	m.By, m.score = "content", rankPhrase
	if heading {
		m.score = rankHeading
	}
	if m.count > 0 && fieldFirst(&m, lines, 0, q) {
		m.score = rankField
	}
	return m, m.count > 0
}

// wordHits ranks the files that have some of the query's words, apart. A
// file's weight is the sum over the words it has of how rare the word is
// (df: files that have it, of files in all), times where it is: title,
// heading or text. So a section about the words beats one that mentions
// them, and a rare word counts more than a common one. full says a file had
// the whole phrase, so a "words" hit is measured against all the words.
// stem cuts a plain English ending, so "failed" also finds "fails" and
// "failure" (words match as substrings). Only words of letters, and only
// when four letters are left: "sendMessage" and "class" stay whole.
func stem(w string) string {
	for _, r := range w {
		if r < 'a' || r > 'z' {
			return w
		}
	}
	for _, end := range []string{"ing", "ed", "es", "s"} {
		if strings.HasSuffix(w, end) && len(w)-len(end) >= 4 && !strings.HasSuffix(w, "ss") {
			return strings.TrimSuffix(w, end)
		}
	}
	return w
}

func wordHits(cands []candidate, terms []string, df []int, files int, full bool) []Match {
	if len(terms) < minWords || len(cands) == 0 {
		return nil
	}
	rare := make([]float64, len(terms))
	all := 0.0
	for i := range terms {
		if df[i] > 0 {
			rare[i] = math.Log(1 + float64(files)/float64(df[i]))
		}
		all += rare[i]
	}
	type scored struct {
		m     Match
		share float64 // rarity of the words it has, unweighted
	}
	var hits []scored
	best := 0.0
	if full {
		best = all
	}
	for _, c := range cands {
		lines := strings.Split(c.body, "\n")
		where := make([]float64, len(terms)) // the best place each word is in
		for i, w := range terms {
			if strings.Contains(c.title, w) {
				where[i] = inTitle
			}
		}
		// A line's value is the rarity of the words on it; the hit is shown
		// on the lines worth the most.
		value := func(l string) (v float64, at, size int) {
			at = -1
			name := fieldName(l)
			for i, w := range terms {
				if k := strings.Index(l, w); k >= 0 {
					v += rare[i]
					if name == w || stem(name) == w { // the row that defines the word is the line to show
						v += rare[i]
					}
					if at < 0 {
						at, size = k, len(w)
					}
				}
			}
			return
		}
		top, inCode := 0.0, false
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "```") {
				inCode = !inCode
			}
			l := strings.ToLower(line)
			place := inText
			if !inCode && strings.HasPrefix(trimmed, "#") {
				place = inHeading
			}
			for i, w := range terms {
				if where[i] < place && strings.Contains(l, w) {
					where[i] = place
				}
			}
			if name := fieldName(l); name != "" {
				for i, w := range terms {
					if name == w && where[i] < inField {
						where[i] = inField
					}
				}
			}
			if v, _, _ := value(l); v > top {
				top = v
			}
		}
		var has []string
		share, weight := 0.0, 0.0
		for i, w := range terms {
			if where[i] > 0 {
				has = append(has, w)
				share += rare[i]
				weight += rare[i] * where[i]
			}
		}
		if len(has) < minWords {
			continue
		}
		m := c.base // the words may be in the title only: then no line to show
		if top > 0 {
			m, _ = collect(c.base, lines, func(l string) (int, int) {
				if v, at, size := value(l); v == top {
					return at, size
				}
				return -1, 0
			})
		}
		m.shift(c.shift)
		m.By, m.score, m.Words = "words", rankWords, has
		m.weight = weight + top/2 // more of the words on one line beats words far apart
		hits = append(hits, scored{m, share})
		best = max(best, share)
	}
	var out []Match
	for _, h := range hits {
		if h.share >= best*keepShare {
			out = append(out, h.m)
		}
	}
	return out
}

func snippet(line string, at, n int) string {
	line = mdLink.ReplaceAllString(line, "$1")
	lower := strings.ToLower(line)
	if i := strings.Index(lower, strings.ToLower(line[min(at, len(line)):min(at+n, len(line))])); i >= 0 {
		at = i
	}
	// Wide enough to reach the value after a name ("timeout … 1 second").
	start := max(0, at-80)
	end := min(len(line), at+n+160)
	for start > 0 && !utf8Start(line[start]) {
		start--
	}
	for end < len(line) && !utf8Start(line[end]) {
		end++
	}
	s := strings.TrimSpace(line[start:end])
	if start > 0 {
		s = "…" + s
	}
	if end < len(line) {
		s += "…"
	}
	return s
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// ---- diff ----

// FileDiff is the change of one file since a point in time.
type FileDiff struct {
	Path   string `json:"path"`
	Title  string `json:"title"`
	Status string `json:"status"` // added, changed, removed
	Diff   string `json:"diff"`
}

// DiffResult is what changed in a source since a version or date.
type DiffResult struct {
	Source   string     `json:"source"`
	Since    int        `json:"since_version"`
	Current  int        `json:"current_version"`
	Versions []int      `json:"versions"`
	Files    []FileDiff `json:"files"`
}

// ResolveSince turns "3", "v3" or a date (YYYY-MM-DD) into the version the
// diff starts from: changes made after it are shown.
func ResolveSince(since string, versions []*Version) (int, error) {
	s := strings.TrimPrefix(strings.TrimSpace(since), "v")
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err == nil && !strings.Contains(s, "-") {
		return n, nil
	}
	t, err := time.Parse("2006-01-02", strings.TrimSpace(since))
	if err != nil {
		return 0, fmt.Errorf("--since takes a version (3 or v3) or a date (2026-11-01), got %q", since)
	}
	base := 0
	for _, v := range versions {
		if v.Time.Before(t) {
			base = v.Version
		}
	}
	return base, nil
}

// Diff compares each file as it was at version since with the current file.
func (s *Store) Diff(name, since string) (*DiffResult, error) {
	if !s.Has(name) {
		return nil, fmt.Errorf("no source named %q", name)
	}
	vs, err := s.Versions(name)
	if err != nil {
		return nil, err
	}
	m, err := s.Manifest(name)
	if err != nil {
		return nil, err
	}
	base, err := ResolveSince(since, vs)
	if err != nil {
		return nil, err
	}
	res := &DiffResult{Source: name, Since: base, Current: m.Version, Versions: []int{}, Files: []FileDiff{}}
	type state struct {
		existed bool
		old     OldFile
	}
	first := map[string]*state{} // the file as it was at base
	for _, v := range vs {
		if v.Version <= base {
			continue
		}
		res.Versions = append(res.Versions, v.Version)
		for _, p := range v.Added {
			if _, ok := first[p]; !ok {
				first[p] = &state{existed: false}
			}
		}
		for _, p := range append(append([]string{}, v.Changed...), v.Removed...) {
			if _, ok := first[p]; !ok {
				first[p] = &state{existed: true, old: v.Old[p]}
			}
		}
	}
	paths := make([]string, 0, len(first))
	for p := range first {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		st := first[p]
		cur, inNow := m.Files[p]
		var now string
		title := st.old.Title
		if inNow {
			data, err := s.ReadFile(name, p)
			if err != nil {
				return nil, err
			}
			_, now, _ = SplitFile(data)
			title = cur.Title
		}
		fd := FileDiff{Path: p, Title: title}
		switch {
		case !st.existed && !inNow:
			continue // added then removed in the range
		case !st.existed:
			fd.Status = "added"
		case !inNow:
			fd.Status = "removed"
		default:
			if st.old.Hash == cur.Hash {
				continue // changed and changed back
			}
			fd.Status = "changed"
		}
		oldText := ""
		if st.existed {
			oldText = withNL(st.old.Body)
		}
		newText := ""
		if inNow {
			newText = withNL(now)
		}
		fd.Diff = udiff.Unified("a/"+p, "b/"+p, oldText, newText)
		res.Files = append(res.Files, fd)
	}
	return res, nil
}

func withNL(s string) string {
	if s == "" || bytes.HasSuffix([]byte(s), []byte("\n")) {
		return s
	}
	return s + "\n"
}
