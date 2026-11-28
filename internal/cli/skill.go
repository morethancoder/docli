package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

// SkillText is the agent skill written by `docli skill`.
const SkillText = `---
name: docli
description: Read docs cheaply through docli instead of loading whole pages or files, both third-party docs downloaded into .docli/ and this project's own markdown folders indexed in place. Use when you need an API, method, type, option, changelog entry or project fact from a source docli has, or when you want to add a docs source.
---

# docli: small indexed docs

docli keeps docs in ` + "`.docli/<source>/`" + ` as small markdown files with YAML
headers, one per method, type or section, with an INDEX.md in every folder.
Never fetch or read a whole docs page into context; ask docli for one piece.

## Read

0. Start with ` + "`docli read <words>`" + `: it searches and prints the text of the best matching sections
   (about 1.5k tokens; ` + "`--budget`" + ` changes it) and lists the other hits, so one call often answers.
   Use the docs' own words: a method, field or heading name works best.
1. ` + "`docli show <name> --json`" + ` returns one section, e.g. ` + "`docli show sendMessage`" + `.
   A path (` + "`available-methods/sendMessage`" + `) or a folder name (returns its INDEX) works too.
   With several sources, name one first: ` + "`docli show <source> <name>`" + `.
   An ambiguous name fails with code ` + "`ambiguous`" + ` and lists the candidates in error.details.
2. ` + "`docli search <words> --json`" + ` when you do not know the name: title matches first, then content.
   A question of several words works: sections that have some of the words rank by how many and how rare.
   The reply holds the best 10 hits; ` + "`hint`" + ` says when there were more (` + "`--limit 0`" + ` for all).
   No match? The reply's ` + "`hint`" + ` lists the pages downloaded; the term may be on a page not added yet.
3. To browse, read ` + "`.docli/INDEX.md`" + `, then ` + "`.docli/<source>/INDEX.md`" + `: each line has the
   item's kind, token count and a one-line summary. Open only the file you need.
4. ` + "`docli tree <source> --json`" + ` lists folders and files with token counts.

Links inside files are relative paths to other files, so follow them with Read.

## Local folders

A source can be a folder of this project's own markdown (` + "`docli add docs --name project-docs`" + `).
Nothing is copied: every read sees the files as they are now, with no sync.

- A small file comes back whole. A big one comes back as an outline; name a section to get only
  its lines: ` + "`docli show project-docs billing.md/refunds`" + `.
- ` + "`show`" + ` gives ` + "`origin`" + ` (the real file) and ` + "`lines`" + `; a search hit gives ` + "`origin`" + ` and a ` + "`line`" + ` counted
  in that file. Edit the real file, never anything under ` + "`.docli/`" + `.
- Every hit has ` + "`source_kind`" + ` (` + "`web`" + ` or ` + "`local`" + `) and ` + "`updated_at`" + `, so you can say how fresh a fact is.
- A doc can list the code it describes in its YAML header: ` + "`covers: [backend/billing/**]`" + `.
  When that code has a commit newer than the doc, the reply's ` + "`stale`" + ` list has a ` + "`may_stale`" + `
  note for it: check the doc against the code before relying on it. docli never edits docs.
- ` + "`diff`" + ` and ` + "`changelog`" + ` do not apply to a folder source; its history is in git.

## Two stores

- ` + "`./.docli`" + ` holds this project's docs. ` + "`~/.docli`" + ` (or ` + "`$DOCLI_HOME`" + `) holds docs shared by
  all projects.
- Reads look in the project first, then in the global store for sources the project doesn't have.
  A name in both resolves to the project copy. Results carry ` + "`\"scope\": \"project\"`" + ` or ` + "`\"global\"`" + `.
- Writes (` + "`add`, `sync`, `remove`" + `) touch only the project unless you pass ` + "`--global`" + `. Add docs
  that many projects use with ` + "`docli add --global <url>`" + `; update them with ` + "`docli sync --global`" + `.

## Keep it current

- Every --json reply has a ` + "`stale`" + ` list. If a web source shows ` + "`\"status\": \"stale\"`" + `,
  run ` + "`docli sync <source> --json`" + ` (or add ` + "`--latest`" + ` to the read command) before relying on it.
- ` + "`docli diff <source> --since <version|YYYY-MM-DD> --json`" + ` shows what changed.
- ` + "`docli changelog <source> --since YYYY-MM-DD --json`" + ` lists the source's own dated changes.

## Add a source

1. ` + "`docli inspect <url> --json`" + ` previews the split (files, largest file, coverage) and writes nothing.
   If it returns ` + "`suggestions`" + `, the URL was a landing page: inspect a suggested URL instead
   (a whole-docs file like ` + "`/docs.md`" + ` or ` + "`/llms-full.txt`" + ` is best). Pages built by JavaScript
   need ` + "`--render browser`" + ` if auto does not pick it.
2. If the split looks wrong, retry with ` + "`--selector`, `--drop`, `--file-level`, `--max-tokens`" + `
   and ` + "`--save`" + ` to keep the rules.
3. ` + "`docli add <url> --json`" + `. A coverage failure (code ` + "`coverage`" + `) means text would be lost:
   fix the rules rather than passing --force.
4. Docs spread over many pages with no whole-docs file: ` + "`docli add <docs-root-url> --site --json`" + ` takes
   every page under that URL's path as one source (` + "`--under /docs/`" + ` names another prefix,
   ` + "`--max-pages`" + ` raises the limit of 100). ` + "`data.site.skipped`" + ` lists pages left out and why.

## Output shape

` + "```json" + `
{"ok": true, "command": "show", "data": {...}, "stale": [...]}
{"ok": false, "command": "show", "error": {"code": "not_found", "message": "..."}, "stale": []}
` + "```" + `
Error codes: usage, not_found, ambiguous, coverage, empty, error.
`

func cmdSkill(a *app) *cobra.Command {
	var out string
	var force bool
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Write docli's guide as a Claude Code skill (optional; `docli agents` covers any agent)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if out == "" {
				base, err := os.Getwd()
				if a.global {
					base, err = os.UserHomeDir() // the user-level skill, for every project
				}
				if err != nil {
					return err
				}
				out = filepath.Join(base, ".claude", "skills", "docli", "SKILL.md")
			}
			if old, err := os.ReadFile(out); err == nil && string(old) != SkillText && !force {
				return errf("usage", "%s exists and differs; pass --force to replace it", a.rel(out))
			}
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(out, []byte(SkillText), 0o644); err != nil {
				return err
			}
			return a.emit(map[string]string{"path": out}, func(w io.Writer) {
				fmt.Fprintf(w, "%s wrote %s\n", styled(a, okS, "✓"), a.rel(out))
			})
		},
	}
	cmd.Flags().StringVar(&out, "out", "", "file to write (default: ./.claude/skills/docli/SKILL.md, or ~/.claude/skills/docli/SKILL.md with --global)")
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing, different file")
	return cmd
}
