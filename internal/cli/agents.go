package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// The docli block in AGENTS.md sits between these markers, so a later run
// replaces it and leaves the rest of the file alone.
const (
	agentsStart = "<!-- docli:start -->"
	agentsEnd   = "<!-- docli:end -->"
)

// AgentsText is the guide `docli agents` writes into AGENTS.md. It is short
// on purpose: agents load that file on every session.
const AgentsText = `## Docs: docli

Read docs through ` + "`docli`" + `: one small indexed piece at a time, never a whole page or file.
Sources are outside docs (downloaded into ` + "`.docli/`" + `) and local folders of this project's own
markdown (indexed in place, always read as the files are now).

- Answer a question in one call: ` + "`docli read <words>`" + ` prints the text of the best matching
  sections (about 1.5k tokens) and lists the other hits. Use the docs' own words: a method, field or
  heading name works best. Start here.
- Find only: ` + "`docli search <words> --json`" + `. Each hit has ` + "`source`, `source_kind`" + ` (` + "`web`" + ` or ` + "`local`" + `),
  ` + "`updated_at`" + `, and for local docs ` + "`origin`" + ` (the real file) and ` + "`line`" + `.
- Read one piece: ` + "`docli show <source> <title or path>`" + `. A big local file returns its
  outline; name a section (` + "`<file>.md/<section>`" + `) to get only those lines.
- Browse: ` + "`docli list`, `docli tree <source>`" + `, or read ` + "`.docli/<source>/INDEX.md`" + `.
- Trust: every ` + "`--json`" + ` reply has a ` + "`stale`" + ` list. ` + "`stale`" + `: a web source changed upstream
  (` + "`docli sync <source>`" + `, or add ` + "`--latest`" + `). ` + "`may_stale`" + `: the code a local doc covers changed
  after the doc, so check it against the code before relying on it.
- Add: ` + "`docli add <url>`" + ` for a docs page, ` + "`docli add <folder> --name <n>`" + ` for a folder of
  markdown; ` + "`docli inspect`" + ` previews either. Docs spread over many pages:
  ` + "`docli add <docs-root-url> --site`" + ` takes every page under that path as one source.
- A local doc names the code it describes in its YAML header (` + "`covers: [path/or/glob/**]`" + `), so
  docli can flag it when that code changes.

` + "`docli --help`" + ` lists the rest.`

// agentsBlock is the marked block as written to the file.
func agentsBlock() string { return agentsStart + "\n" + AgentsText + "\n" + agentsEnd + "\n" }

// mergeAgents puts the docli block into the text of an AGENTS.md: in place of
// an older block, or at the end. Everything else is kept as it is.
func mergeAgents(old string) string {
	block := agentsBlock()
	i := strings.Index(old, agentsStart)
	j := strings.Index(old, agentsEnd)
	if i >= 0 && j > i {
		rest := strings.TrimPrefix(old[j+len(agentsEnd):], "\n")
		return old[:i] + block + rest
	}
	switch {
	case strings.TrimSpace(old) == "":
		return block
	case strings.HasSuffix(old, "\n\n"):
		return old + block
	case strings.HasSuffix(old, "\n"):
		return old + "\n" + block
	}
	return old + "\n\n" + block
}

func cmdAgents(a *app) *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "agents",
		Short: "Add docli's guide to AGENTS.md, the file any coding agent reads",
		Long: `Add or update a short docli block in the project's AGENTS.md, so any agent
that reads that file knows how to search and read docs through docli. The
block sits between two marker comments: a later run replaces it, and the rest
of the file is never touched. The file is created when it is missing.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if out == "" {
				if a.global {
					return errf("usage", "there is no one global file every agent reads; name it with --out <file>")
				}
				wd, err := os.Getwd()
				if err != nil {
					return err
				}
				out = filepath.Join(wd, "AGENTS.md")
			}
			old, err := os.ReadFile(out)
			created := errors.Is(err, fs.ErrNotExist)
			if err != nil && !created {
				return err
			}
			next := mergeAgents(string(old))
			changed := next != string(old)
			if changed {
				if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(out, []byte(next), 0o644); err != nil {
					return err
				}
			}
			return a.emit(map[string]any{"path": out, "changed": changed, "created": created}, func(w io.Writer) {
				switch {
				case created:
					fmt.Fprintf(w, "%s created %s with the docli block\n", styled(a, okS, "✓"), a.rel(out))
				case changed:
					fmt.Fprintf(w, "%s updated the docli block in %s\n", styled(a, okS, "✓"), a.rel(out))
				default:
					fmt.Fprintf(w, "%s %s already has the current docli block\n", styled(a, okS, "✓"), a.rel(out))
				}
			})
		},
	}
	cmd.Flags().StringVar(&out, "out", "", "file to write (default: ./AGENTS.md)")
	return cmd
}
