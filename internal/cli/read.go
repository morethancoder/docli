package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/morethancoder/docli/internal/outline"
	"github.com/morethancoder/docli/internal/store"
	"github.com/spf13/cobra"
)

// ReadSection is one section `docli read` prints.
type ReadSection struct {
	Source     string    `json:"source"`
	Scope      string    `json:"scope"`
	Path       string    `json:"path"`
	Title      string    `json:"title"`
	Kind       string    `json:"kind"`
	Tokens     int       `json:"tokens"`            // of the text given here
	Partial    bool      `json:"partial,omitempty"` // the section is larger: only the part around the match is given
	SourceKind string    `json:"source_kind"`
	UpdatedAt  time.Time `json:"updated_at,omitzero"`
	Content    string    `json:"content"`
}

// ReadOther is a further hit that did not fit: one line, to read with show.
type ReadOther struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Title  string `json:"title"`
	Tokens int    `json:"tokens"`
}

// ReadData is the reply of `docli read`.
type ReadData struct {
	Query    string        `json:"query"`
	Tokens   int           `json:"tokens"`
	Sections []ReadSection `json:"sections"`
	Others   []ReadOther   `json:"others"`
}

// readHits is how many search hits a read looks at; readSections is the most
// it prints in full.
const (
	readHits     = 8
	readSections = 3
)

func cmdRead(a *app) *cobra.Command {
	var source string
	var budget int
	cmd := &cobra.Command{
		Use:   "read <words>",
		Short: "Search and print the best matching sections in one call",
		Long: `Search, then print the text of the best matching sections, up to a token
budget: the answer in one call instead of a search and a show. The best hit
is always given (cut to the part around the match when it is larger than the
budget); further hits are given while they fit, and the rest are listed.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			refs, err := a.target(source)
			if err != nil {
				return err
			}
			if err := a.read(refs); err != nil {
				return err
			}
			q := strings.Join(args, " ")
			ms, _, err := a.search(q, refs, readHits)
			if err != nil {
				return err
			}
			d := ReadData{Query: q, Sections: []ReadSection{}, Others: []ReadOther{}}
			if len(ms) == 0 {
				a.hint = a.missHint(q, refs)
			}
			for _, m := range ms {
				left := budget - d.Tokens
				first := len(d.Sections) == 0
				if !first && (len(d.Sections) >= readSections || m.Tokens > left) {
					d.Others = append(d.Others, ReadOther{Source: m.Source, Path: m.Path, Title: m.Title, Tokens: m.Tokens})
					continue
				}
				st := a.store
				if m.Scope == scopeGlobal && a.fallback != nil {
					st = a.fallback
				}
				raw, err := st.ReadFile(m.Source, m.Path)
				if err != nil {
					return err
				}
				text, partial := around(string(raw), m.Match, left, q)
				s := ReadSection{Source: m.Source, Scope: m.Scope, Path: m.Path, Title: m.Title, Kind: m.Kind,
					Tokens: outline.Tokens(text), Partial: partial, SourceKind: m.SourceKind, UpdatedAt: m.UpdatedAt, Content: text}
				d.Sections = append(d.Sections, s)
				d.Tokens += s.Tokens
			}
			return a.emit(d, func(w io.Writer) {
				if len(d.Sections) == 0 {
					fmt.Fprintf(w, "no matches for %q\n", q)
					return
				}
				for _, s := range d.Sections {
					age := "synced " + ago(s.UpdatedAt)
					if s.SourceKind == store.KindLocal {
						age = "edited " + ago(s.UpdatedAt)
					}
					part := ""
					if s.Partial {
						part = " · part of a larger section: `docli show " + s.Source + " " + s.Path + "` for all of it"
					}
					fmt.Fprintf(w, "=== %s · %s/%s · %s%s\n%s\n\n", s.Title, s.Source, s.Path, age, part, strings.TrimSpace(s.Content))
				}
				if len(d.Others) > 0 {
					fmt.Fprintln(w, "Also matched (read with `docli show <source> <path>`):")
					for _, o := range d.Others {
						fmt.Fprintf(w, "- %s · %s %s · %s\n", o.Title, o.Source, o.Path, tok(o.Tokens))
					}
				}
			})
		},
	}
	cmd.Flags().StringVar(&source, "source", "", "read only this source")
	cmd.Flags().IntVar(&budget, "budget", 1500, "most tokens of doc text to print")
	return cmd
}

// around is a stored file's text without its YAML header. A text over the
// budget is cut to the lines around the match (whole lines, the heading
// kept), and partial says so.
func around(raw string, m store.Match, budget int, query string) (text string, partial bool) {
	lines := strings.Split(raw, "\n")
	start := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				start = i + 1
				break
			}
		}
	}
	body := lines[start:]
	if text = strings.Join(body, "\n"); outline.Tokens(text) <= budget {
		return text, false
	}
	// The match's line counts from the top of a stored file, header included;
	// a folder source's line counts in the real file, so the first line with a
	// word of the query is taken there.
	at := 0
	if m.Origin == "" && m.Line > start {
		at = min(m.Line-1-start, len(body)-1)
	} else {
	find:
		for i, l := range body {
			l = strings.ToLower(l)
			for _, w := range strings.Fields(strings.ToLower(query)) {
				if len(w) >= 4 && strings.Contains(l, w) && !strings.HasPrefix(l, "#") {
					at = i
					break find
				}
			}
		}
	}
	lo, hi, used := at, at+1, outline.Tokens(body[at])
	for lo > 0 || hi < len(body) {
		grew := false
		if hi < len(body) {
			if t := outline.Tokens(body[hi]) + 1; used+t <= budget {
				used, hi, grew = used+t, hi+1, true
			}
		}
		if lo > 0 {
			if t := outline.Tokens(body[lo-1]) + 1; used+t <= budget {
				used, lo, grew = used+t, lo-1, true
			}
		}
		if !grew {
			break
		}
	}
	out := body[lo:hi]
	if lo > 0 {
		out = append([]string{"# " + m.Title, "…"}, out...)
	}
	if hi < len(body) {
		out = append(out, "…")
	}
	return strings.Join(out, "\n"), true
}
