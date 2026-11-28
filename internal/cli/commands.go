package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"charm.land/glamour/v2"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/morethancoder/docli/internal/config"
	"github.com/morethancoder/docli/internal/engine"
	"github.com/morethancoder/docli/internal/outline"
	"github.com/morethancoder/docli/internal/parse"
	"github.com/morethancoder/docli/internal/plan"
	"github.com/morethancoder/docli/internal/store"
	"github.com/morethancoder/docli/internal/tui"
)

func newRoot(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:   "docli",
		Short: "Download docs into small indexed files that agents can read cheaply",
		Long: `docli downloads a docs site into .docli/ as small markdown files with YAML
headers, one per item, in folders with an INDEX.md map at every level. It
syncs only what changed, keeps versions, and checks for updates.

It also indexes a local folder of markdown in place (docli add <folder>):
nothing is copied, reads see the files as they are now, and a big file is
served one section at a time.

Reads look in ./.docli first, then in the global store (~/.docli, or
$DOCLI_HOME) for sources this project doesn't have. Writes go to ./.docli
unless --global is given.

Agents: pass --json for a fixed output format (see docs/json.md), read
.docli/<source>/INDEX.md first, then open one file. ` + "`docli agents`" + ` writes this
workflow into AGENTS.md.`,
		Version:       buildInfo().Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return a.setup(cmd)
		},
	}
	pf := root.PersistentFlags()
	pf.BoolVar(&a.jsonOut, "json", false, "print the result as JSON (fixed format, no colour, no prompts)")
	pf.StringVar(&a.path, "path", "", "docs folder to use (default: ./.docli, then the global store for reads)")
	pf.BoolVar(&a.global, "global", false, "use the global store shared by all projects (~/.docli, or $DOCLI_HOME)")
	pf.BoolVar(&a.latest, "latest", false, "check for updates first, sync if stale, then answer")
	pf.BoolVar(&a.noCheck, "no-check", false, "skip the update check")
	root.AddCommand(
		cmdAdd(a), cmdInspect(a), cmdSync(a), cmdList(a), cmdTree(a), cmdShow(a),
		cmdSearch(a), cmdRead(a), cmdDiff(a), cmdChangelog(a), cmdBrowse(a), cmdCheck(a), cmdRemove(a), cmdAgents(a), cmdSkill(a),
		cmdVersion(a), cmdUpdate(a),
	)
	return root
}

// ---- shared helpers ----

// target picks the sources a read command works on: the named one (project
// copy first, then global), or all of them.
func (a *app) target(name string) ([]srcRef, error) {
	if name != "" {
		r, ok := a.lookup(name)
		if !ok {
			return nil, errf("not_found", "no source named %q (see `docli list`)", name)
		}
		return []srcRef{r}, nil
	}
	refs, _, err := a.all()
	if err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return nil, a.emptyErr()
	}
	return refs, nil
}

// one picks a single source: the named one, or the only one there is. With
// no name, the project's sources come first: a global source is picked only
// when the project has none.
func (a *app) one(name string) (srcRef, error) {
	refs, err := a.target(name)
	if err != nil {
		return srcRef{}, err
	}
	if name == "" {
		if own := scoped(refs, a.store); len(own) > 0 {
			refs = own
		}
	}
	if len(refs) > 1 {
		return srcRef{}, errf("usage", "more than one source (%s); name one", refNames(refs))
	}
	return refs[0], nil
}

// read prepares a read command: --latest first, then the background check.
// --latest writes to a global source only when the command works on that one
// source; over many sources it syncs the project's alone.
func (a *app) read(refs []srcRef) error {
	if a.latest && !a.noCheck {
		if err := a.latestFor(a.latestRefs(refs)); err != nil {
			return err
		}
	}
	a.beginChecks(refs)
	return nil
}

func (a *app) rel(p string) string {
	wd, _ := os.Getwd()
	if r, err := filepath.Rel(wd, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}

func termWidth() int {
	if w, _, err := term.GetSize(os.Stdout.Fd()); err == nil && w > 20 {
		return min(w, 120)
	}
	return 100
}

func tok(n int) string {
	switch {
	case n >= 10000:
		return fmt.Sprintf("%dk tok", (n+500)/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk tok", float64(n)/1000)
	default:
		return fmt.Sprintf("%d tok", n)
	}
}

// ---- add / inspect ----

type ruleFlags struct {
	name, selector, render, format string
	preset, base                   string
	drop, include, ignore          []string
	fileLevel, maxTokens, collapse int
	site                           bool
	under                          string
	maxPages                       int
}

func (r *ruleFlags) bind(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&r.name, "name", "", "source name (folder under .docli)")
	f.StringVar(&r.preset, "preset", "", "use a built-in preset's rules ("+strings.Join(config.PresetNames(), ", ")+")")
	f.StringVar(&r.selector, "selector", "", "CSS selector of the content region (HTML)")
	f.StringSliceVar(&r.drop, "drop", nil, "CSS selectors to remove before parsing (repeatable)")
	f.StringVar(&r.render, "render", "", "auto (static, then headless browser if the page looks empty), static, or browser (runs JavaScript)")
	f.StringVar(&r.format, "format", "", "auto, html or markdown")
	f.StringVar(&r.base, "base", "", "real address of a saved page, so its links resolve to the site")
	f.IntVar(&r.fileLevel, "file-level", 0, "heading level that becomes one file (0 = by size)")
	f.IntVar(&r.maxTokens, "max-tokens", 0, "split a section further when it is over this many tokens")
	f.IntVar(&r.collapse, "collapse-tokens", 0, "keep a section with sub-headings as one file under this size")
	f.BoolVar(&r.site, "site", false, "take every docs page of the site under the URL's path as one source (pages from /sitemap.xml, else by following links)")
	f.StringVar(&r.under, "under", "", "site source: the path prefix pages must have, e.g. /docs/ (default: the URL's path)")
	f.IntVar(&r.maxPages, "max-pages", config.DefaultMaxPages, "site source: stop when the site has more pages than this")
	f.StringSliceVar(&r.include, "include", nil, "folder or site source: only files or URL paths matching this glob, e.g. 'guides/**' (repeatable)")
	f.StringSliceVar(&r.ignore, "ignore", nil, "folder or site source: skip files or URL paths matching this glob, e.g. 'drafts', '**/*.mdx' or '1.x/**' (repeatable)")
}

// resolve builds a source's rules: the saved source.yaml when there is one,
// else a known preset, else defaults; then the flags that were given.
func (a *app) resolve(cmd *cobra.Command, arg string, r *ruleFlags) (*config.Source, bool, error) {
	var src *config.Source
	saved := false
	if a.store.Has(arg) && !strings.Contains(arg, "/") {
		s, err := a.store.Config(arg)
		if err != nil {
			return nil, false, err
		}
		src, saved = s, true
	} else if abs, ok := dirArg(arg); ok {
		s, was, err := a.resolveFolder(abs, r)
		if err != nil {
			return nil, false, err
		}
		src, saved = s, was
	} else {
		url := arg
		if !strings.Contains(url, "://") {
			if abs, err := filepath.Abs(url); err == nil {
				if _, err := os.Stat(abs); err == nil {
					url = "file://" + abs
				}
			}
		}
		var preset *config.Source
		if r.preset != "" {
			p, ok := config.Preset(r.preset)
			if !ok {
				return nil, false, errf("usage", "no preset %q (have: %s)", r.preset, strings.Join(config.PresetNames(), ", "))
			}
			preset = p
		} else if p, ok := config.ForURL(url); ok {
			preset = p
		}
		name := r.name
		if name == "" {
			if preset != nil {
				name = preset.Name
			} else {
				name = config.NameFromURL(url)
			}
		}
		if a.store.Has(name) {
			s, err := a.store.Config(name)
			if err != nil {
				return nil, false, err
			}
			src, saved = s, true
			src.URL = url
		} else if preset != nil {
			src = preset
			src.URL = url
		} else {
			src = &config.Source{URL: url}
		}
		src.Name = name
	}
	f := cmd.Flags()
	if f.Changed("selector") {
		src.Selector = r.selector
	}
	if f.Changed("drop") {
		src.Drop = r.drop
	}
	if f.Changed("render") {
		src.Render = r.render
	}
	if f.Changed("format") {
		src.Format = r.format
	}
	if f.Changed("base") {
		src.Base = r.base
	}
	if f.Changed("file-level") {
		src.FileLevel = r.fileLevel
	}
	if f.Changed("max-tokens") {
		src.MaxTokens = r.maxTokens
	}
	if f.Changed("collapse-tokens") {
		src.CollapseTokens = r.collapse
	}
	if f.Changed("include") {
		src.Include = r.include
	}
	if f.Changed("ignore") {
		src.Ignore = r.ignore
	}
	if f.Changed("site") && !r.site {
		src.Site = nil
	} else if r.site || f.Changed("under") || f.Changed("max-pages") {
		if src.Site == nil {
			src.Site = &config.Site{}
		}
		if f.Changed("under") {
			src.Site.Under = r.under
		}
		if f.Changed("max-pages") {
			src.Site.MaxPages = r.maxPages
		}
	}
	src.Defaults()
	if err := src.Validate(); err != nil {
		return nil, false, errf("usage", "%v", err)
	}
	return src, saved, nil
}

// AddData is the --json data of add and of each sync entry.
type AddData struct {
	*store.Result
	Scope       string              `json:"scope"`
	Dir         string              `json:"dir"`
	Parser      string              `json:"parser"`
	Rendered    bool                `json:"rendered"`
	Note        string              `json:"note,omitempty"`
	Coverage    plan.Coverage       `json:"coverage"`
	Warnings    []string            `json:"warnings"`
	Suggestions []engine.Suggestion `json:"suggestions,omitempty"` // where the docs may be, when the page looks like a landing page
	SourceKind  string              `json:"source_kind"`           // web, or local for a folder source
	Site        *parse.SiteReport   `json:"site,omitempty"`        // site sources: pages found, written and skipped
	Folder      string              `json:"folder,omitempty"`      // folder sources: the folder indexed in place
}

func cmdAdd(a *app) *cobra.Command {
	var r ruleFlags
	var force bool
	cmd := &cobra.Command{
		Use:   "add <url|file|folder>",
		Short: "Download a docs source, or index a local folder of markdown in place",
		Long: `Download a docs page (HTML, a JavaScript-built page, markdown or llms.txt),
split it by headings into folders and files, and write it under .docli/<name>/.
Rules are saved to .docli/<name>/source.yaml and reused by sync.

A folder (docli add docs --name project-docs) becomes one source from every
markdown file under it. Nothing is copied: docli keeps an index, reads the
real files as they are now, and serves a big file one section at a time.
Narrow it with --include and --ignore.

docli reads one page per source. Give it the page that holds the docs, not the
site's home page: a whole-docs file (/llms-full.txt, /docs.md) is best. If the
page looks like a landing page, add lists likely docs URLs (data.suggestions).

A site with no whole-docs file: --site (docli add https://x.dev/docs/ --site)
takes every page under the URL's path as one source, with folders that mirror
the URL paths. Pages come from /sitemap.xml, else from following links. A page
that fails to load or to split is skipped and listed (data.site.skipped).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			src, _, err := a.resolve(cmd, args[0], &r)
			if err != nil {
				return err
			}
			if src.Folder() {
				d, err := a.addFolder(src)
				if err != nil {
					return err
				}
				return a.emit(d, func(w io.Writer) {
					printFolderAdd(a, w, d)
					fmt.Fprintf(w, "\nNext: `docli search <words>`, or read %s\n", a.rel(filepath.Join(d.Dir, "INDEX.md")))
				})
			}
			res, l, err := engine.Sync(context.Background(), a.store, src, force)
			if err != nil {
				return err
			}
			d := addData(a, res, l)
			d.Suggestions = engine.Suggest(context.Background(), l)
			landing := engine.Thin(l)
			if h := suggestHint(a, d.Suggestions, landing); h != "" {
				a.hint = h
			}
			return a.emit(d, func(w io.Writer) {
				mark := styled(a, okS, "✓")
				switch {
				case !d.Coverage.OK:
					mark = styled(a, warnS, "⚠ written with --force:")
				case len(d.Suggestions) > 0 && landing:
					mark = styled(a, warnS, "⚠ landing page only:")
				}
				fmt.Fprintf(w, "%s %s v%d · %d files · %s → %s\n", mark, styled(a, boldS, src.Name),
					res.Version, res.Files, tok(res.Tokens), a.rel(d.Dir))
				printLoadInfo(a, w, d)
				printSite(a, w, d.Site)
				printSuggestions(a, w, d.Suggestions, landing)
				fmt.Fprintf(w, "\nNext: read %s, or `docli show <name>`\n", a.rel(filepath.Join(d.Dir, "INDEX.md")))
			})
		},
	}
	r.bind(cmd)
	cmd.Flags().BoolVar(&force, "force", false, "write even if the coverage check fails")
	return cmd
}

func addData(a *app, res *store.Result, l *engine.Loaded) AddData {
	w := l.Plan.Warnings
	if w == nil {
		w = []string{}
	}
	a.siteHint(l.Result.Site)
	return AddData{Result: res, Scope: a.scope, Dir: a.store.Dir(res.Source), Parser: l.Result.Parser, Rendered: l.Result.Rendered,
		Note: l.Result.Note, Coverage: l.Plan.Coverage, Warnings: w, SourceKind: store.KindWeb, Site: l.Result.Site}
}

// printSite says how many pages a site source has and lists the skipped ones.
func printSite(a *app, w io.Writer, rep *parse.SiteReport) {
	if rep == nil {
		return
	}
	fmt.Fprintf(w, "  %s\n", styled(a, dimS, fmt.Sprintf("site: %d of %d pages under %s (found by %s)", rep.Pages, rep.Found, rep.Under, rep.FoundBy)))
	for i, s := range rep.Skipped {
		if i == 10 {
			fmt.Fprintf(w, "  %s\n", styled(a, dimS, fmt.Sprintf("… and %d more skipped (see --json)", len(rep.Skipped)-10)))
			break
		}
		fmt.Fprintf(w, "  %s %s: %s\n", styled(a, warnS, "skipped:"), s.URL, s.Reason)
	}
}

// siteHint tells the agent what to do about a site source that found a
// single page: the prefix is probably one page, not the docs root.
func (a *app) siteHint(rep *parse.SiteReport) {
	if rep != nil && rep.Found == 1 && a.hint == "" {
		a.hint = fmt.Sprintf("only one page is under %s. To take more of the site, name the docs root: `--under /docs/` (or give its URL)", rep.Under)
	}
}

// suggestHint is the envelope hint for a page that split into few files.
// A short page under a docs path (an overview) gets a softer hint.
func suggestHint(a *app, s []engine.Suggestion, landing bool) string {
	if len(s) == 0 {
		return ""
	}
	where := "the list above"
	if a.jsonOut {
		where = "data.suggestions"
	}
	if !landing {
		return fmt.Sprintf("few files: this page may be an overview. The whole docs are in one file: try `docli add %s` (more in %s)", s[0].URL, where)
	}
	return fmt.Sprintf("this looks like a landing page, not the docs. Try `docli add %s` (more in %s); if the old source is not needed, `docli remove` it", s[0].URL, where)
}

func printSuggestions(a *app, w io.Writer, s []engine.Suggestion, landing bool) {
	if len(s) == 0 {
		return
	}
	head := "few files: this may be a landing page. The docs may be at:"
	if !landing {
		head = "few files: this may be an overview. The whole docs are also at:"
	}
	fmt.Fprintf(w, "  %s\n", styled(a, warnS, head))
	for _, x := range s {
		fmt.Fprintf(w, "    %s  %s\n", x.URL, styled(a, dimS, x.Why))
	}
}

func printLoadInfo(a *app, w io.Writer, d AddData) {
	how := d.Parser
	if d.Rendered {
		how += ", rendered in headless browser"
	}
	fmt.Fprintf(w, "  %s\n", styled(a, dimS, "parsed as "+how))
	if d.Note != "" {
		fmt.Fprintf(w, "  %s\n", styled(a, dimS, d.Note))
	}
	fmt.Fprintf(w, "  %s\n", coverageLine(a, d.Coverage))
	for _, warn := range d.Warnings {
		fmt.Fprintf(w, "  %s %s\n", styled(a, warnS, "warning:"), warn)
	}
}

// InspectData is the --json data of inspect.
type InspectData struct {
	Source      *config.Source      `json:"source"`
	Saved       bool                `json:"saved"`
	Parser      string              `json:"parser"`
	Rendered    bool                `json:"rendered"`
	Note        string              `json:"note,omitempty"`
	Title       string              `json:"title"`
	Headings    map[string]int      `json:"headings"` // count per level: "h2": 14
	Files       int                 `json:"files"`
	Folders     int                 `json:"folders"`
	Tokens      int                 `json:"tokens"`
	Largest     *PlanItem           `json:"largest,omitempty"`
	Coverage    plan.Coverage       `json:"coverage"`
	Warnings    []string            `json:"warnings"`
	Suggestions []engine.Suggestion `json:"suggestions,omitempty"`
	Site        *parse.SiteReport   `json:"site,omitempty"` // site sources: pages found, planned and skipped
	landing     bool                // the page looks like a landing page, not an overview
	Tree        []*PlanNode         `json:"tree"`
}

// PlanItem is one planned file.
type PlanItem struct {
	Path   string `json:"path"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Tokens int    `json:"tokens"`
}

// PlanNode is a planned folder or file, for tree output.
type PlanNode struct {
	Name     string      `json:"name"`
	Path     string      `json:"path"`
	Title    string      `json:"title"`
	Kind     string      `json:"kind"`
	Tokens   int         `json:"tokens"`
	Items    int         `json:"items,omitempty"`
	Children []*PlanNode `json:"children,omitempty"`
	More     int         `json:"more,omitempty"` // children not shown (depth limit)
}

func cmdInspect(a *app) *cobra.Command {
	var r ruleFlags
	var save bool
	var depth int
	cmd := &cobra.Command{
		Use:   "inspect <url|file|name>",
		Short: "Preview how a source would be split, without writing docs",
		Long: `Fetch and parse a source and show the planned folders and files, heading
counts, the largest file and the coverage check. Nothing is written unless
--save is given, which stores the rules in .docli/<name>/source.yaml so add
and sync reuse them.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			src, saved, err := a.resolve(cmd, args[0], &r)
			if err != nil {
				return err
			}
			if src.Folder() {
				if save {
					if err := a.store.SaveConfig(src); err != nil {
						return err
					}
					saved = true
				}
				d, err := a.inspectFolder(src, saved, depth)
				if err != nil {
					return err
				}
				return a.emit(d, func(w io.Writer) { printFolderInspect(a, w, d) })
			}
			l, err := engine.Prepare(context.Background(), src)
			if err != nil {
				return err
			}
			if save {
				if err := a.store.SaveConfig(src); err != nil {
					return err
				}
				saved = true
			}
			d := inspectData(src, saved, l, depth)
			a.siteHint(d.Site)
			d.Suggestions = engine.Suggest(context.Background(), l)
			d.landing = engine.Thin(l)
			if !d.Coverage.OK {
				// A failing preview is an error, so scripts and agents see it in
				// the exit code; the preview itself travels in the details.
				if !a.jsonOut {
					printInspect(a, a.out, d)
				}
				return &Error{Code: "coverage", Msg: (&engine.CoverageError{Coverage: d.Coverage}).Error(), Details: d}
			}
			if h := suggestHint(a, d.Suggestions, d.landing); h != "" {
				a.hint = h
			}
			return a.emit(d, func(w io.Writer) { printInspect(a, w, d) })
		},
	}
	r.bind(cmd)
	cmd.Flags().BoolVar(&save, "save", false, "save these rules for the source")
	cmd.Flags().IntVar(&depth, "depth", 2, "folder levels to show")
	return cmd
}

func inspectData(src *config.Source, saved bool, l *engine.Loaded, depth int) InspectData {
	d := InspectData{Source: src, Saved: saved, Parser: l.Result.Parser, Rendered: l.Result.Rendered,
		Note: l.Result.Note, Title: l.Result.Doc.Title, Headings: map[string]int{}, Coverage: l.Plan.Coverage,
		Warnings: l.Plan.Warnings, Site: l.Result.Site}
	if d.Warnings == nil {
		d.Warnings = []string{}
	}
	outline.Walk(l.Result.Doc.Root, func(n *outline.Node) {
		if n.Level > 0 {
			d.Headings[fmt.Sprintf("h%d", n.Level)]++
		}
	})
	if l.Result.Doc.TitleInContent {
		d.Headings["h1"]++ // hoisted page title
	}
	var items []treeItem
	for _, f := range l.Plan.Files {
		if f.Index {
			d.Folders++
		} else {
			d.Files++
			d.Tokens += f.Tokens
		}
		items = append(items, treeItem{path: f.Path, title: f.Title, kind: f.Kind, tokens: f.Tokens, items: f.Items, total: f.Total, index: f.Index})
	}
	if lg := l.Plan.Largest; lg != nil {
		d.Largest = &PlanItem{Path: lg.Path, Title: lg.Title, Kind: lg.Kind, Tokens: lg.Tokens}
	}
	d.Tree = buildTree(items, "", depth)
	return d
}

func printInspect(a *app, w io.Writer, d InspectData) {
	fmt.Fprintf(w, "%s  %s\n", styled(a, titleS, d.Title), styled(a, dimS, d.Source.URL))
	how := d.Parser
	if d.Rendered {
		how += " (headless browser)"
	}
	levels := make([]string, 0, len(d.Headings))
	for l, n := range d.Headings {
		levels = append(levels, fmt.Sprintf("%s %d", l, n))
	}
	sort.Strings(levels)
	fmt.Fprintf(w, "parsed as %s · headings: %s\n", how, strings.Join(levels, ", "))
	if d.Note != "" {
		fmt.Fprintln(w, styled(a, dimS, d.Note))
	}
	fileLevel := "by size"
	if d.Source.FileLevel > 0 {
		fileLevel = fmt.Sprintf("h%d", d.Source.FileLevel)
	}
	fmt.Fprintf(w, "rules: name %s · selector %q · one file per %s · split over %d tok · keep whole under %d tok\n",
		d.Source.Name, d.Source.Selector, fileLevel, d.Source.MaxTokens, d.Source.CollapseTokens)
	fmt.Fprintf(w, "plan: %d files in %d folders · %s", d.Files, d.Folders, tok(d.Tokens))
	if d.Largest != nil {
		fmt.Fprintf(w, " · largest %s (%s)", d.Largest.Path, tok(d.Largest.Tokens))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, coverageLine(a, d.Coverage))
	printSite(a, w, d.Site)
	for _, warn := range d.Warnings {
		fmt.Fprintf(w, "%s %s\n", styled(a, warnS, "warning:"), warn)
	}
	printSuggestions(a, w, d.Suggestions, d.landing)
	fmt.Fprintln(w)
	printTree(a, w, d.Source.Name+"/", d.Tree)
	if d.Saved {
		fmt.Fprintf(w, "\nrules saved to %s\n", a.rel(filepath.Join(a.store.Dir(d.Source.Name), "source.yaml")))
	} else {
		fmt.Fprintln(w, styled(a, dimS, "\nnothing written; --save keeps these rules, `docli add` writes the docs"))
	}
}

func coverageLine(a *app, c plan.Coverage) string {
	if c.OK {
		return styled(a, okS, fmt.Sprintf("coverage ok: all %d source words are in exactly one file", c.SourceWords))
	}
	return styled(a, warnS, fmt.Sprintf("coverage FAILED: %d missing, %d duplicated of %d words (%s)",
		c.Missing, c.Duplicated, c.SourceWords, strings.Join(c.Examples, ", ")))
}

// ---- sync ----

func cmdSync(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "sync [name...]",
		Short: "Re-fetch sources and rewrite only what changed",
		RunE: func(cmd *cobra.Command, args []string) error {
			names := args
			if len(names) == 0 {
				all, err := a.store.Sources()
				if err != nil {
					return err
				}
				names = all
				if err := a.noteStaleGlobal(); err != nil {
					return err
				}
				if len(names) == 0 && len(a.notes) == 0 {
					if refs, _, err := a.all(); err != nil {
						return err
					} else if len(refs) == 0 {
						return a.emptyErr()
					}
				}
				if len(names) == 0 {
					a.hint = "this project has no sources; global ones update with `docli sync --global`"
				}
			}
			out := []AddData{}
			var lossy []bool
			for _, n := range names {
				if !a.store.Has(n) {
					return a.notHere("sync", n)
				}
				src, err := a.store.Config(n)
				if err != nil {
					return err
				}
				if src.Folder() {
					d, err := a.addFolder(src)
					if err != nil {
						return fmt.Errorf("%s: %w", n, err)
					}
					out = append(out, d)
					lossy = append(lossy, false)
					continue
				}
				res, l, err := engine.Sync(context.Background(), a.store, src, force)
				if err != nil {
					return fmt.Errorf("%s: %w", n, err)
				}
				out = append(out, addData(a, res, l))
				lossy = append(lossy, !l.Plan.Coverage.OK)
			}
			return a.emit(out, func(w io.Writer) {
				for i, d := range out {
					mark := styled(a, okS, "✓")
					if lossy[i] {
						mark = styled(a, warnS, "⚠ coverage check fails:")
					}
					if !d.Changed {
						fmt.Fprintf(w, "%s %s up to date (v%d, %d files)\n", mark, styled(a, boldS, d.Source), d.Version, d.Files)
						continue
					}
					fmt.Fprintf(w, "%s %s v%d · %s added, %s changed, %s removed · %d files written\n",
						mark, styled(a, boldS, d.Source), d.Version,
						styled(a, addS, fmt.Sprint(len(d.Added))), styled(a, warnS, fmt.Sprint(len(d.Modified))),
						styled(a, delS, fmt.Sprint(len(d.Removed))), d.Written)
					for _, p := range limitList(d.Added, 10) {
						fmt.Fprintf(w, "  %s %s\n", styled(a, addS, "+"), p)
					}
					for _, p := range limitList(d.Modified, 10) {
						fmt.Fprintf(w, "  %s %s\n", styled(a, warnS, "~"), p)
					}
					for _, p := range limitList(d.Removed, 10) {
						fmt.Fprintf(w, "  %s %s\n", styled(a, delS, "-"), p)
					}
					printSite(a, w, d.Site)
					if d.Version > 1 && d.SourceKind != store.KindLocal {
						fmt.Fprintf(w, "  see the changes: docli diff %s --since %d\n", d.Source, d.Version-1)
					}
				}
			})
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "write even if the coverage check fails")
	return cmd
}

func limitList(s []string, n int) []string {
	if len(s) <= n {
		return s
	}
	return append(append([]string{}, s[:n]...), fmt.Sprintf("… and %d more", len(s)-n))
}

// ---- list ----

// SourceInfo is one row of list.
type SourceInfo struct {
	Name     string    `json:"name"`
	Scope    string    `json:"scope"`              // project or global
	Shadowed bool      `json:"shadowed,omitempty"` // a project source of the same name hides this global copy
	Title    string    `json:"title"`
	URL      string    `json:"url"`
	Dir      string    `json:"dir"`
	Version  int       `json:"version"`
	Files    int       `json:"files"`
	Tokens   int       `json:"tokens"`
	SyncedAt time.Time `json:"synced_at"`
	// SourceKind is web, or local for a folder source indexed in place.
	SourceKind string `json:"source_kind"`
	// FileTokens lists each real file of a folder source (with --files).
	FileTokens []FileTokens `json:"file_tokens,omitempty"`
}

// FileTokens is the size of one real file of a folder source.
type FileTokens struct {
	Path   string `json:"path"`
	Tokens int    `json:"tokens"`
}

func cmdList(a *app) *cobra.Command {
	var files bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the docs sources in this folder",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			refs, shadowed, err := a.all()
			if err != nil {
				return err
			}
			if err := a.read(refs); err != nil {
				return err
			}
			out := []SourceInfo{}
			info := func(r srcRef, hidden bool) error {
				m, err := r.St.Manifest(r.Name)
				if err != nil {
					return err
				}
				n, toks := m.Counts()
				si := SourceInfo{Name: r.Name, Scope: r.Scope, Shadowed: hidden, Title: m.Title, URL: m.URL,
					Dir: r.St.Dir(r.Name), Version: m.Version, Files: n, Tokens: toks, SyncedAt: m.SyncedAt, SourceKind: m.SourceKind()}
				if files {
					for p, o := range m.Origins {
						si.FileTokens = append(si.FileTokens, FileTokens{Path: p, Tokens: o.Tokens})
					}
					sort.Slice(si.FileTokens, func(i, j int) bool { return si.FileTokens[i].Path < si.FileTokens[j].Path })
				}
				out = append(out, si)
				return nil
			}
			for _, r := range refs {
				if err := info(r, false); err != nil {
					return err
				}
			}
			for _, r := range shadowed {
				if err := info(r, true); err != nil {
					return err
				}
			}
			return a.emit(out, func(w io.Writer) {
				if len(out) == 0 {
					if a.fallback != nil {
						fmt.Fprintf(w, "No docs in %s or in the global store %s yet. Add some with: docli add <url> (this project) or docli add --global <url> (all projects)\n",
							a.rel(a.store.Root), a.fallback.Root)
						return
					}
					fmt.Fprintf(w, "No docs in %s yet. Add some with: docli add <url>\n", a.rel(a.store.Root))
					return
				}
				for _, s := range out {
					name := styled(a, titleS, s.Name)
					switch {
					case s.Shadowed:
						name += " " + styled(a, dimS, "(global, hidden by the project copy)")
					case s.Scope == scopeGlobal:
						name += " " + styled(a, dimS, "(global)")
					}
					when := "synced " + ago(s.SyncedAt)
					if s.SourceKind == store.KindLocal {
						when = "local, read in place · indexed " + ago(s.SyncedAt)
					}
					line := fmt.Sprintf("v%d · %d files · %s · %s", s.Version, s.Files, tok(s.Tokens), when)
					if s.SourceKind != store.KindLocal {
						line += " · " + s.URL // a folder source's title already names its folder
					}
					fmt.Fprintf(w, "%s  %s\n  %s\n", name, s.Title, styled(a, dimS, line))
					for _, f := range s.FileTokens {
						fmt.Fprintf(w, "    %s  %s\n", f.Path, styled(a, dimS, tok(f.Tokens)))
					}
				}
			})
		},
	}
	cmd.Flags().BoolVar(&files, "files", false, "also list each real file of a folder source with its tokens")
	return cmd
}

// ---- tree ----

type treeItem struct {
	path, title, kind    string
	tokens, items, total int
	index                bool
}

// buildTree turns flat file paths into nested nodes under prefix, cut at
// depth folder levels.
func buildTree(items []treeItem, prefix string, depth int) []*PlanNode {
	byDir := map[string][]treeItem{}
	idx := map[string]treeItem{}
	for _, it := range items {
		if !strings.HasPrefix(it.path, prefix) {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(it.path))
		if dir == "." {
			dir = ""
		}
		if it.index {
			idx[dir] = it
			if dir == strings.TrimSuffix(prefix, "/") {
				continue
			}
			parent := filepath.ToSlash(filepath.Dir(dir))
			if parent == "." {
				parent = ""
			}
			byDir[parent] = append(byDir[parent], it)
			continue
		}
		byDir[dir] = append(byDir[dir], it)
	}
	var walk func(dir string, d int) []*PlanNode
	walk = func(dir string, d int) []*PlanNode {
		var out []*PlanNode
		for _, it := range byDir[dir] {
			if it.index {
				fdir := strings.TrimSuffix(it.path, "/INDEX.md")
				n := &PlanNode{Name: filepath.Base(fdir) + "/", Path: it.path, Title: it.title, Kind: "folder", Tokens: it.total, Items: it.items}
				if d < depth {
					n.Children = walk(fdir, d+1)
				} else {
					n.More = it.items
				}
				out = append(out, n)
				continue
			}
			out = append(out, &PlanNode{Name: filepath.Base(it.path), Path: it.path, Title: it.title, Kind: it.kind, Tokens: it.tokens})
		}
		sort.SliceStable(out, func(i, j int) bool {
			fi, fj := out[i].Kind == "folder", out[j].Kind == "folder"
			if out[i].Kind == "overview" || out[j].Kind == "overview" {
				return out[i].Kind == "overview" && out[j].Kind != "overview"
			}
			if fi != fj {
				return fi
			}
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		})
		return out
	}
	return walk(strings.TrimSuffix(prefix, "/"), 1)
}

func cmdTree(a *app) *cobra.Command {
	var depth int
	cmd := &cobra.Command{
		Use:   "tree [source] [folder] | tree <source>/<folder>",
		Short: "Show the folders and files of a source",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && strings.Contains(args[0], "/") {
				// tree telegram/available-methods, the same form show takes
				args = strings.SplitN(args[0], "/", 2)
				if strings.Trim(args[1], "/") == "" {
					args = args[:1]
				}
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			r, err := a.one(name)
			if err != nil {
				return err
			}
			if err := a.read([]srcRef{r}); err != nil {
				return err
			}
			n := r.Name
			m, err := r.St.Manifest(n)
			if err != nil {
				return err
			}
			prefix := ""
			if len(args) > 1 {
				prefix = strings.Trim(args[1], "/") + "/"
				if _, ok := m.Files[prefix+"INDEX.md"]; !ok {
					return errf("not_found", "no folder %q in %s", strings.TrimSuffix(prefix, "/"), n)
				}
			}
			var items []treeItem
			for p, f := range m.Files {
				it := treeItem{path: p, title: f.Title, kind: f.Kind, tokens: f.Tokens, index: f.Index}
				items = append(items, it)
			}
			fillFolderTotals(items, m)
			nodes := buildTree(items, prefix, depth)
			return a.emit(nodes, func(w io.Writer) {
				root := n + "/" + prefix
				if r.Scope == scopeGlobal {
					root += " (global)"
				}
				printTree(a, w, root, nodes)
			})
		},
	}
	cmd.Flags().IntVar(&depth, "depth", 2, "folder levels to show")
	return cmd
}

// fillFolderTotals counts items and tokens of each folder from the manifest.
func fillFolderTotals(items []treeItem, m *store.Manifest) {
	for i := range items {
		if !items[i].index {
			continue
		}
		dir := strings.TrimSuffix(items[i].path, "INDEX.md")
		for p, f := range m.Files {
			if f.Parent == items[i].path {
				items[i].items++
			}
			if !f.Index && strings.HasPrefix(p, dir) {
				items[i].total += f.Tokens
			}
		}
	}
}

func printTree(a *app, w io.Writer, root string, nodes []*PlanNode) {
	fmt.Fprintln(w, styled(a, titleS, root))
	var walk func(ns []*PlanNode, pre string)
	walk = func(ns []*PlanNode, pre string) {
		for i, n := range ns {
			branch, next := "├── ", "│   "
			if i == len(ns)-1 {
				branch, next = "└── ", "    "
			}
			label := n.Name
			meta := ""
			if n.Kind == "folder" {
				label = styled(a, boldS, n.Name)
				meta = fmt.Sprintf("%d items · %s", n.Items, tok(n.Tokens))
			} else {
				meta = fmt.Sprintf("%s · %s", n.Kind, tok(n.Tokens))
			}
			fmt.Fprintf(w, "%s%s%s  %s\n", styled(a, dimS, pre), styled(a, dimS, branch), label, styled(a, dimS, meta))
			walk(n.Children, pre+next)
		}
	}
	walk(nodes, "")
}

// ---- show ----

// ShowData is the --json data of show.
type ShowData struct {
	Source    string `json:"source"`
	Scope     string `json:"scope"` // project or global: the store the file came from
	Path      string `json:"path"`
	File      string `json:"file"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Tokens    int    `json:"tokens"`
	Bytes     int    `json:"bytes"`
	Version   int    `json:"version,omitempty"`
	SourceURL string `json:"source_url"`
	Content   string `json:"content"`
	// SourceKind is web or local. A local entry also names the real file it
	// comes from (file is its full path), its lines, and when it last changed.
	SourceKind string    `json:"source_kind"`
	Origin     string    `json:"origin,omitempty"`
	Lines      string    `json:"lines,omitempty"`
	UpdatedAt  time.Time `json:"updated_at,omitzero"`
}

func cmdShow(a *app) *cobra.Command {
	var source string
	var raw bool
	cmd := &cobra.Command{
		Use:   "show [source] <name|path|folder>",
		Short: "Print one section (or a folder's INDEX)",
		Long: `Print one stored file. The reference can be a section title (sendMessage),
a path (available-methods/sendMessage), or a folder (available-methods), which
prints that folder's INDEX.md. With two arguments the first names the
source: ` + "`docli show datastar data-on`" + `.

In a folder source a small file prints whole. A big file prints its outline
(sections with sizes); name a section to print just its lines:
` + "`docli show project-docs billing.md/refunds`" + `. The header gives the real file
and line range.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 2 {
				if source != "" && source != args[0] {
					return errf("usage", "source given twice: %q and --source %q", args[0], source)
				}
				source, args = args[0], args[1:]
			}
			refs, err := a.target(source)
			if err != nil {
				return err
			}
			latest := a.latest && !a.noCheck
			if latest {
				// Sync first, so a section that is new upstream can be found.
				if err := a.latestFor(a.latestRefs(refs)); err != nil {
					return err
				}
				a.latest = false
			}
			hit, r, err := a.find(args[0], source)
			if err != nil {
				return err
			}
			if latest && source == "" && r.Scope == scopeGlobal && len(refs) > 1 {
				// The answer came from a global source left out above: sync
				// that one copy, then look again.
				if err := a.latestFor([]srcRef{r}); err != nil {
					return err
				}
				if hit, r, err = a.find(args[0], source); err != nil {
					return err
				}
			}
			// Check only the source the answer came from.
			if err := a.read([]srcRef{r}); err != nil {
				return err
			}
			data, err := r.St.ReadFile(hit.Source, hit.Path)
			if err != nil {
				return err
			}
			h, body, _ := store.SplitFile(data)
			d := ShowData{Source: hit.Source, Scope: r.Scope, Path: hit.Path, File: filepath.Join(r.St.Dir(hit.Source), filepath.FromSlash(hit.Path)),
				Title: h.Title, Kind: h.Kind, Tokens: h.Tokens, Bytes: len(data), Version: h.Version, SourceURL: h.Source, Content: string(data),
				SourceKind: store.KindWeb}
			md := "# " + h.Title + "\n\n" + body
			if l := a.local(r); l != nil {
				d.SourceKind = store.KindLocal
				d.UpdatedAt = l.m.SyncedAt
				if file, _, text, ok := r.St.Local(hit.Source, hit.Path); ok {
					d.File, d.Lines, md = file, h.Lines, string(text)
				}
				if hit.Origin != "" { // an entry of one real file, or that file's outline
					d.Origin = hit.Origin
					d.UpdatedAt = l.editedAt(r, hit.Origin)
					a.docNotes(r, l, []string{hit.Origin})
				}
			} else if m, err := r.St.Manifest(hit.Source); err == nil {
				d.UpdatedAt = m.SyncedAt
			}
			return a.emit(d, func(w io.Writer) {
				if !a.tty || raw {
					w.Write(data)
					return
				}
				where := hit.Source + "/" + hit.Path
				if r.Scope == scopeGlobal {
					where += " (global)"
				}
				from := h.Source
				if d.Lines != "" {
					from = fmt.Sprintf("%s lines %s · edited %s", d.Origin, d.Lines, ago(d.UpdatedAt))
				}
				fmt.Fprintf(w, "%s  %s\n", styled(a, dimS, where),
					styled(a, dimS, fmt.Sprintf("%s · %s · %s", h.Kind, tok(h.Tokens), from)))
				fmt.Fprint(w, renderMarkdown(md, termWidth()))
			})
		},
	}
	cmd.Flags().StringVar(&source, "source", "", "look only in this source")
	cmd.Flags().BoolVar(&raw, "raw", false, "print the file as stored, even in a terminal")
	return cmd
}

func renderMarkdown(md string, width int) string {
	initStyles()
	style := "dark"
	if !isDark {
		style = "light"
	}
	r, err := glamour.NewTermRenderer(glamour.WithStandardStyle(style), glamour.WithWordWrap(width))
	if err != nil {
		return md
	}
	out, err := r.Render(md)
	if err != nil {
		return md
	}
	return out
}

// ---- search ----

func cmdSearch(a *app) *cobra.Command {
	var source string
	var limit int
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Find sections by name, then by content",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			refs, err := a.target(source)
			if err != nil {
				return err
			}
			if err := a.read(refs); err != nil {
				return err
			}
			q := strings.Join(args, " ")
			ms, total, err := a.search(q, refs, limit)
			if err != nil {
				return err
			}
			if len(ms) == 0 {
				a.hint = a.missHint(q, refs)
			} else if total > len(ms) {
				a.hint = fmt.Sprintf("showing the best %d of %d hits. Use more exact words (a method, field or heading name), or pass --limit %d",
					len(ms), total, total)
			}
			return a.emit(ms, func(w io.Writer) {
				if len(ms) == 0 {
					fmt.Fprintf(w, "no matches for %q\n", q)
					return
				}
				for _, m := range ms {
					where := fmt.Sprintf("%s/%s · %s", m.Source, m.Path, tok(m.Tokens))
					if m.Scope == scopeGlobal {
						where += " · global"
					}
					if m.SourceKind == store.KindLocal {
						where += " · local · edited " + ago(m.UpdatedAt)
					} else {
						where += " · web · synced " + ago(m.UpdatedAt)
					}
					fmt.Fprintf(w, "%s  %s  %s\n", styled(a, boldS, m.Title), styled(a, kindS, m.Kind), styled(a, dimS, where))
					if m.Snippet != "" {
						at := fmt.Sprintf("line %d: ", m.Line)
						if m.Origin != "" {
							at = fmt.Sprintf("%s:%d: ", m.Origin, m.Line)
						}
						if m.By == "words" {
							at = fmt.Sprintf("words apart (%s) · ", strings.Join(m.Words, ", ")) + at
						}
						fmt.Fprintf(w, "    %s\n", styled(a, dimS, at)+m.Snippet)
						for _, l := range m.More {
							fmt.Fprintf(w, "    %s\n", styled(a, dimS, fmt.Sprintf("line %d: ", l.Line))+l.Snippet)
						}
					}
				}
			})
		},
	}
	cmd.Flags().StringVar(&source, "source", "", "search only this source")
	cmd.Flags().IntVar(&limit, "limit", 10, "most results to return (0 = all)")
	return cmd
}

// SearchHit is one search result and the store it came from.
type SearchHit struct {
	store.Match
	Scope string `json:"scope"`
	// SourceKind is web or local. UpdatedAt is how fresh the hit is: a local
	// doc's last edit (its last commit, or the file time when uncommitted),
	// a web source's last sync.
	SourceKind string    `json:"source_kind"`
	UpdatedAt  time.Time `json:"updated_at,omitzero"`
}

// search runs a query over refs, store by store: project hits first (ranked),
// then global hits (ranked). limit applies to the combined list.
// It also returns how many hits there were before the cut.
func (a *app) search(q string, refs []srcRef, limit int) ([]SearchHit, int, error) {
	out := []SearchHit{}
	total := 0
	for _, st := range []*store.Store{a.store, a.fallback} {
		if st == nil {
			continue
		}
		names := projectNames(refs, st)
		if len(names) == 0 {
			continue
		}
		ms, err := st.SearchIn(q, names, 0)
		if err != nil {
			return nil, 0, err
		}
		scope := a.scope
		if st == a.fallback {
			scope = scopeGlobal
		}
		// Say how fresh each hit is, and flag local docs whose code moved on.
		infos := map[string]*localInfo{}
		synced := map[string]time.Time{}
		for _, r := range scoped(refs, st) {
			infos[r.Name] = a.local(r)
			if m, err := st.Manifest(r.Name); err == nil {
				synced[r.Name] = m.SyncedAt
			}
		}
		total += len(ms)
		for _, m := range ms {
			if limit > 0 && len(out) >= limit {
				break
			}
			if len(out) >= fullHits {
				m.More = nil // lower hits: one line each keeps the reply small
			}
			h := SearchHit{Match: m, Scope: scope, SourceKind: store.KindWeb, UpdatedAt: synced[m.Source]}
			if l := infos[m.Source]; l != nil {
				r := srcRef{Name: m.Source, Scope: scope, St: st}
				h.SourceKind = store.KindLocal
				if m.Origin != "" {
					h.UpdatedAt = l.editedAt(r, m.Origin)
					a.docNotes(r, l, []string{m.Origin})
				}
			}
			out = append(out, h)
		}
	}
	return out, total, nil
}

// fullHits is how many of the best search hits show their further matching
// lines; the hits below them show one line each.
const fullHits = 5

// missHint says where else a term may be when a search finds nothing: each
// source is one page, so the term may be on a page that was never added.
func (a *app) missHint(q string, refs []srcRef) string {
	var pages []string
	web := false
	for _, r := range refs {
		if src, err := r.St.Config(r.Name); err == nil {
			where := src.URL
			if src.Folder() {
				where = "local folder " + src.Dir
			} else {
				web = true
			}
			pages = append(pages, r.Name+" ("+where+")")
		}
	}
	next := "Try other words, or a heading or file name"
	if web {
		next = "The term may be on a page that is not downloaded; add it with `docli add <url>`"
	}
	return fmt.Sprintf("nothing here matches %q (a query of several words needs two of them in one section). These sources were searched: %s. %s",
		q, strings.Join(pages, ", "), next)
}

// ---- diff ----

func cmdDiff(a *app) *cobra.Command {
	var since string
	var stat bool
	cmd := &cobra.Command{
		Use:   "diff [source]",
		Short: "Show what changed since a version or a date (no git needed)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && strings.Contains(args[0], "/") {
				// tree telegram/available-methods, the same form show takes
				args = strings.SplitN(args[0], "/", 2)
				if strings.Trim(args[1], "/") == "" {
					args = args[:1]
				}
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			r, err := a.one(name)
			if err != nil {
				return err
			}
			if folderOf(r) != nil {
				return errf("usage", "%s is a local folder indexed in place: docli keeps no copies of it, so its history is in git (`git log -p -- <file>`)", r.Name)
			}
			if err := a.read([]srcRef{r}); err != nil {
				return err
			}
			n := r.Name
			if since == "" {
				m, err := r.St.Manifest(n)
				if err != nil {
					return err
				}
				since = fmt.Sprint(max(m.Version-1, 0))
			}
			d, err := r.St.Diff(n, since)
			if err != nil {
				return errf("usage", "%v", err)
			}
			if stat {
				for i := range d.Files {
					d.Files[i].Diff = ""
				}
			}
			return a.emit(d, func(w io.Writer) { printDiff(a, w, d, stat) })
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "version (3, v3) or date (2026-11-01); default: the previous version")
	cmd.Flags().BoolVar(&stat, "stat", false, "list changed files only")
	return cmd
}

func printDiff(a *app, w io.Writer, d *store.DiffResult, stat bool) {
	if len(d.Files) == 0 {
		fmt.Fprintf(w, "%s: no changes since v%d (now v%d)\n", d.Source, d.Since, d.Current)
		return
	}
	fmt.Fprintf(w, "%s: %d files changed since v%d (now v%d)\n\n", styled(a, titleS, d.Source), len(d.Files), d.Since, d.Current)
	for _, f := range d.Files {
		mark := map[string]string{"added": "+", "removed": "-", "changed": "~"}[f.Status]
		fmt.Fprintf(w, "%s %s  %s\n", mark, styled(a, boldS, f.Path), styled(a, dimS, f.Status))
		if stat {
			continue
		}
		for _, line := range strings.Split(strings.TrimRight(f.Diff, "\n"), "\n") {
			switch {
			case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
				fmt.Fprintln(w, styled(a, dimS, line))
			case strings.HasPrefix(line, "@@"):
				fmt.Fprintln(w, styled(a, hunkS, line))
			case strings.HasPrefix(line, "+"):
				fmt.Fprintln(w, styled(a, addS, line))
			case strings.HasPrefix(line, "-"):
				fmt.Fprintln(w, styled(a, delS, line))
			default:
				fmt.Fprintln(w, line)
			}
		}
		fmt.Fprintln(w)
	}
}

// ---- changelog ----

func cmdChangelog(a *app) *cobra.Command {
	var since, until string
	cmd := &cobra.Command{
		Use:   "changelog [source]",
		Short: "Show the source's dated changelog (e.g. Telegram's Recent changes)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && strings.Contains(args[0], "/") {
				// tree telegram/available-methods, the same form show takes
				args = strings.SplitN(args[0], "/", 2)
				if strings.Trim(args[1], "/") == "" {
					args = args[:1]
				}
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			r, err := a.one(name)
			if err != nil {
				return err
			}
			if folderOf(r) != nil {
				return errf("usage", "%s is a local folder indexed in place: it has no changelog section, and its history is in git (`git log -- <file>`)", r.Name)
			}
			if err := a.read([]srcRef{r}); err != nil {
				return err
			}
			n := r.Name
			for _, d := range []string{since, until} {
				if d != "" {
					if _, err := time.Parse("2006-01-02", d); err != nil {
						return errf("usage", "dates are YYYY-MM-DD, got %q", d)
					}
				}
			}
			all, err := r.St.Changelog(n)
			if err != nil {
				return err
			}
			out := []store.Change{}
			for _, c := range all {
				if (since == "" || c.Date >= since) && (until == "" || c.Date <= until) {
					out = append(out, c)
				}
			}
			return a.emit(out, func(w io.Writer) {
				if len(out) == 0 {
					src, _ := r.St.Config(n)
					if src != nil && src.Changelog == "" {
						fmt.Fprintf(w, "%s has no changelog section set (changelog: in source.yaml)\n", n)
						return
					}
					fmt.Fprintln(w, "no changelog entries in that range")
					return
				}
				for _, c := range out {
					fmt.Fprintf(w, "%s  %s\n", styled(a, titleS, c.Date), styled(a, dimS, c.Path))
					for _, it := range c.Items {
						fmt.Fprintf(w, "  • %s\n", it)
					}
					fmt.Fprintln(w)
				}
			})
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "entries on or after this date (YYYY-MM-DD)")
	cmd.Flags().StringVar(&until, "until", "", "entries on or before this date (YYYY-MM-DD)")
	return cmd
}

// ---- check ----

func cmdCheck(a *app) *cobra.Command {
	var background bool
	cmd := &cobra.Command{
		Use:   "check [name...]",
		Short: "Check now whether sources changed upstream, and which local docs may be stale (does not sync)",
		RunE: func(cmd *cobra.Command, args []string) error {
			var refs []srcRef
			if len(args) == 0 {
				all, err := a.target("")
				if err != nil {
					return err
				}
				refs = all
			}
			for _, n := range args {
				r, ok := a.lookup(n)
				if !ok {
					return errf("not_found", "no source named %q", n)
				}
				refs = append(refs, r)
			}
			notes := []StaleNote{}
			for _, r := range refs {
				r.St.ReadOnly = true // a check reports; it never saves an index
				if folderOf(r) != nil {
					if background {
						continue
					}
					fn, err := a.folderCheck(r)
					if err != nil {
						return err
					}
					notes = append(notes, fn...)
					continue
				}
				st, err := engine.Check(context.Background(), r.St, r.Name)
				if st == nil {
					if background {
						continue
					}
					return err
				}
				note, _ := noteFor(r, st)
				notes = append(notes, note)
			}
			if background {
				return nil // result is saved; the next command reports it
			}
			return a.emit(notes, func(w io.Writer) {
				for _, n := range notes {
					mark := styled(a, okS, "✓")
					if n.Status != "fresh" {
						mark = styled(a, warnS, "⚠")
					}
					name := styled(a, boldS, n.Source)
					if n.Scope == scopeGlobal {
						name += styled(a, dimS, " (global)")
					}
					fmt.Fprintf(w, "%s %s: %s\n", mark, name, n.Message)
				}
			})
		},
	}
	cmd.Flags().BoolVar(&background, "background", false, "save the result only (used by the automatic check)")
	_ = cmd.Flags().MarkHidden("background")
	return cmd
}

// ---- remove ----

func cmdRemove(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Delete a source's docs and record (a folder source: only its index, never the docs)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !a.store.Has(args[0]) {
				return a.notHere("remove", args[0])
			}
			if err := a.store.Remove(args[0]); err != nil {
				return err
			}
			return a.emit(map[string]string{"removed": args[0]}, func(w io.Writer) {
				fmt.Fprintf(w, "removed %s\n", args[0])
			})
		},
	}
}

// ---- browse ----

func cmdBrowse(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "browse [source]",
		Short: "Browse docs in an interactive terminal UI",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if a.jsonOut {
				return errf("usage", "browse is interactive; use tree, show, search or diff with --json")
			}
			if !isTerminal(os.Stdout) || !isTerminal(os.Stdin) {
				return errf("usage", "browse needs a terminal; use tree, show or search instead")
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			refs, err := a.target(name)
			if err != nil {
				return err
			}
			if err := a.read(refs); err != nil {
				return err
			}
			start := ""
			if len(refs) == 1 {
				start = refs[0].Name
			}
			all, _, err := a.all()
			if err != nil {
				return err
			}
			sources := make([]tui.Source, len(all))
			for i, r := range all {
				sources[i] = tui.Source{Name: r.Name, Global: r.Scope == scopeGlobal, Store: r.St}
			}
			if err := tui.Run(sources, start); err != nil {
				return err
			}
			a.printNotes(a.finishChecks())
			return nil
		},
	}
}
