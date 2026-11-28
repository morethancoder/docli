// Package gitlog asks git when files last changed. docli uses it for folder
// sources: how old a doc is, and whether the code it covers moved after it.
// Everything here is read-only, and a missing git or repo just means "no
// answer".
package gitlog

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Timeout caps one git call, so a huge repo cannot stall a read.
var Timeout = 5 * time.Second

// Repo is the git repository a folder lives in.
type Repo struct {
	Root   string // top-level folder
	Head   string // current commit, "" in a repo with no commits
	Prefix string // the opened folder relative to Root, "" or ending in "/"
}

// Commit is the last commit that touched a path.
type Commit struct {
	Time    int64  `json:"time"` // unix seconds
	Hash    string `json:"hash"`
	Subject string `json:"subject,omitempty"`
}

func git(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.quotepath=off"}, args...)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// Open finds the repository that holds dir. It returns nil when dir is not
// in a git repository or git is not installed.
func Open(dir string) *Repo {
	out, err := git(dir, "rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return nil
	}
	r := &Repo{Root: lines[0]}
	if len(lines) > 1 {
		r.Prefix = lines[1]
	}
	if head, err := git(dir, "rev-parse", "HEAD"); err == nil {
		r.Head = strings.TrimSpace(head)
	}
	return r
}

// FileTimes returns the last commit time of every file under the opened
// folder, keyed by path relative to Root.
func (r *Repo) FileTimes() map[string]int64 {
	out := map[string]int64{}
	if r.Head == "" {
		return out
	}
	spec := ":(top)" + strings.TrimSuffix(r.Prefix, "/")
	if r.Prefix == "" {
		spec = ":(top)"
	}
	log, err := git(r.Root, "log", "--format=%x01%ct", "--name-only", "--", spec)
	if err != nil {
		return out
	}
	var at int64
	for _, line := range strings.Split(log, "\n") {
		if t, ok := strings.CutPrefix(line, "\x01"); ok {
			at, _ = strconv.ParseInt(strings.TrimSpace(t), 10, 64)
			continue
		}
		if line == "" {
			continue
		}
		if _, seen := out[line]; !seen { // newest first: the first time is the last commit
			out[line] = at
		}
	}
	return out
}

// Dirty lists the files under the opened folder with uncommitted changes
// (edited, staged or untracked), keyed by path relative to Root.
func (r *Repo) Dirty() map[string]bool {
	out := map[string]bool{}
	spec := ":(top)" + strings.TrimSuffix(r.Prefix, "/")
	if r.Prefix == "" {
		spec = ":(top)"
	}
	st, err := git(r.Root, "status", "--porcelain", "-z", "--untracked-files=all", "--", spec)
	if err != nil {
		return out
	}
	parts := strings.Split(st, "\x00")
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if len(p) < 4 {
			continue
		}
		out[p[3:]] = true
		if p[0] == 'R' || p[0] == 'C' {
			i++ // the next field is the path it was renamed from
		}
	}
	return out
}

// Last returns the last commit that touched a path or glob (relative to
// Root). ok is false when nothing matches or there are no commits.
func (r *Repo) Last(pattern string) (Commit, bool) {
	if r.Head == "" {
		return Commit{}, false
	}
	spec := ":(top)" + pattern
	if strings.ContainsAny(pattern, "*?[") {
		spec = ":(top,glob)" + pattern
	}
	out, err := git(r.Root, "log", "-1", "--format=%ct%x09%h%x09%s", "--", spec)
	if err != nil {
		return Commit{}, false
	}
	f := strings.SplitN(strings.TrimSpace(out), "\t", 3)
	if len(f) < 2 {
		return Commit{}, false
	}
	t, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return Commit{}, false
	}
	c := Commit{Time: t, Hash: f[1]}
	if len(f) == 3 {
		c.Subject = f[2]
	}
	return c, true
}
