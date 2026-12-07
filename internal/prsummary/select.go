package prsummary

import (
	"strings"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

// Branch is the pull request's branch, as checked out in the repo.
type Branch struct {
	Repo      string
	Name      string // e.g. "fix-login"
	MergeBase string // where it forked from the base branch; "" if unknown
}

// OnBranch picks the sessions recorded for this branch, keeping their order.
//
// A session that knows its branch belongs if the names match. Older
// sessions (and ones run on a detached HEAD) are matched by history
// instead: the commit checked out when the session started must be on the
// branch, at or after the point where it forked from the base branch.
func OnBranch(sessions []*store.Session, b Branch) []*store.Session {
	var out []*store.Session
	for _, s := range sessions {
		if s.Repo != b.Repo {
			continue
		}
		if s.Branch != "" {
			if s.Branch == b.Name {
				out = append(out, s)
			}
			continue
		}
		if b.onHistory(startCommit(b.Repo, s.BeforeSHA)) {
			out = append(out, s)
		}
	}
	return out
}

// startCommit is the commit checked out when a session started: the parent
// of its "before" snapshot. "" if the repo had no commits then, or the
// snapshot is gone.
func startCommit(repo, before string) string {
	if before == "" {
		return ""
	}
	out, err := gitx.Run(repo, nil, nil, "rev-parse", "--verify", "--quiet", before+"^1")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// onHistory reports whether commit is on the branch since it forked.
func (b Branch) onHistory(commit string) bool {
	if commit == "" {
		return false
	}
	if !isAncestor(b.Repo, commit, "HEAD") {
		return false
	}
	return b.MergeBase == "" || isAncestor(b.Repo, b.MergeBase, commit)
}

func isAncestor(repo, a, b string) bool {
	_, err := gitx.Run(repo, nil, nil, "merge-base", "--is-ancestor", a, b)
	return err == nil
}
