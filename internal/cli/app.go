// Package cli is docli's command line: cobra commands, the --json envelope,
// human output and the stale check that runs around each command.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/morethancoder/docli/internal/engine"
	"github.com/morethancoder/docli/internal/store"
	"github.com/morethancoder/docli/internal/update"
)

// Version is set at build time.
var Version = "dev"

// app holds global flags and output state for one run.
type app struct {
	hint    string // set by a command before emit
	jsonOut bool
	path    string
	global  bool
	latest  bool
	noCheck bool

	out, errOut io.Writer
	tty         bool         // stdout is a terminal: styled output
	store       *store.Store // where writes go: ./.docli, --path, or the global store with --global
	scope       string       // scope of store: project or global
	fallback    *store.Store // global store that reads fall back to; nil with --path or --global
	command     string
	checks      *checker
	notes       []StaleNote                             // extra notes a command adds (sync: stale global sources)
	spawn       func(root string, names []string) error // starts the background check; tests replace it
	newUpdater  func() *update.Client                   // tests point update at a fake release server
	exePath     string                                  // tests: the binary update replaces
	gits        map[string]*docGit                      // git view per folder source, opened once
	noted       map[string]bool                         // docs already given a may_stale note
}

// Envelope is the fixed --json shape of every command (see docs/json.md).
type Envelope struct {
	OK      bool        `json:"ok"`
	Command string      `json:"command"`
	Data    any         `json:"data,omitempty"`
	Stale   []StaleNote `json:"stale"`
	Hint    string      `json:"hint,omitempty"` // what to try next, when the answer may be incomplete
	Error   *ErrorBody  `json:"error,omitempty"`
}

// ErrorBody is the error part of the envelope.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// Error is an error with a stable code for --json.
type Error struct {
	Code    string
	Msg     string
	Details any
}

func (e *Error) Error() string { return e.Msg }

func errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// codeOf maps any error to a stable code.
func codeOf(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var amb *store.AmbiguousError
	if errors.As(err, &amb) {
		return &Error{Code: "ambiguous", Msg: err.Error(), Details: amb.Hits}
	}
	var cov *engine.CoverageError
	if errors.As(err, &cov) {
		return &Error{Code: "coverage", Msg: err.Error(), Details: cov.Coverage}
	}
	var nf *store.NotFoundError
	if errors.As(err, &nf) && len(nf.Suggestions) > 0 {
		return &Error{Code: "not_found", Msg: err.Error(), Details: nf.Suggestions}
	}
	if errors.Is(err, store.ErrNotFound) {
		return &Error{Code: "not_found", Msg: err.Error()}
	}
	return &Error{Code: "error", Msg: err.Error()}
}

func (a *app) setup(cmd *cobra.Command) error {
	a.command = cmd.Name()
	if err := a.openStores(); err != nil {
		return err
	}
	a.tty = !a.jsonOut && isTerminal(os.Stdout)
	if os.Getenv("DOCLI_NO_CHECK") == "1" {
		a.noCheck = true
	}
	return nil
}

func isTerminal(f *os.File) bool { return term.IsTerminal(f.Fd()) }

// emit prints a command's result: the JSON envelope, or the human form.
func (a *app) emit(data any, human func(w io.Writer)) error {
	notes := append(a.finishChecks(), a.notes...)
	a.saveGit()
	if a.jsonOut {
		return writeJSON(a.out, Envelope{OK: true, Command: a.command, Data: data, Stale: notes, Hint: a.hint})
	}
	if human != nil {
		human(a.out)
	}
	if a.hint != "" {
		fmt.Fprintf(a.errOut, "%s %s\n", styled(a, dimS, "hint:"), a.hint)
	}
	a.printNotes(notes)
	return nil
}

// fail prints an error in the right form and returns the exit code.
func (a *app) fail(err error) int {
	e := codeOf(err)
	if a.jsonOut {
		notes := []StaleNote{}
		if a.checks != nil {
			notes = a.finishChecks()
		}
		_ = writeJSON(a.out, Envelope{OK: false, Command: a.command, Stale: notes,
			Error: &ErrorBody{Code: e.Code, Message: e.Msg, Details: e.Details}})
		return 1
	}
	fmt.Fprintln(a.errOut, styleErr(a, "error: ")+e.Msg)
	return 1
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Execute runs docli and returns the exit code.
func Execute(args []string, stdout, stderr io.Writer) int {
	return execute(&app{out: stdout, errOut: stderr}, args)
}

// execute runs one command on a prepared app (tests set fields such as spawn).
func execute(a *app, args []string) int {
	stdout, stderr := a.out, a.errOut
	root := newRoot(a)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.Execute(); err != nil {
		if a.command == "" {
			a.command = "docli"
			if c, _, ferr := root.Find(args); ferr == nil && c != root {
				a.command = c.Name()
			}
			a.jsonOut = a.jsonOut || hasFlag(args, "--json")
			if _, isErr := err.(*Error); !isErr {
				err = &Error{Code: "usage", Msg: err.Error()}
			}
		}
		return a.fail(err)
	}
	return 0
}

func hasFlag(args []string, f string) bool {
	for _, a := range args {
		if a == f {
			return true
		}
	}
	return false
}
