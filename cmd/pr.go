package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/prsummary"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

type prOptions struct {
	base        string
	post        bool
	pr          int
	hidePrompts bool
	maxSteps    int
}

func newPrCmd() *cobra.Command {
	var o prOptions
	c := &cobra.Command{
		Use:   "pr [session-id...]",
		Short: "Summarize this branch's agent sessions for its pull request",
		Long: "Writes a Markdown summary of the agent sessions behind the current branch:\n" +
			"time and cost, broken repo rules, possible loops, commands that failed\n" +
			"before passing, and a short timeline of each session. By default it is\n" +
			"printed, so you can read it first: it includes your prompts and the\n" +
			"commands the agent ran (--hide-prompts leaves prompts out).\n\n" +
			"--post puts it on the branch's pull request with the GitHub CLI (gh),\n" +
			"and later runs update that same comment instead of adding another.\n\n" +
			"Sessions are the ones recorded on this branch. Sessions recorded before\n" +
			"tracelet kept branch names are matched by history: they count if they\n" +
			"started on a commit this branch is built on, after it forked from the\n" +
			"base branch. Name session IDs to choose them yourself.",
		Example: "  tracelet pr                  # print the summary for this branch\n" +
			"  tracelet pr --post           # post or update it on the branch's PR\n" +
			"  tracelet pr 12 14 --post     # just these sessions\n" +
			"  tracelet pr --base develop   # the branch forked from develop",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPr(cmd.OutOrStdout(), cmd.ErrOrStderr(), o, args)
		},
	}
	c.Flags().StringVar(&o.base, "base", "", "the branch the PR merges into (default: the PR's base, else the repo's default branch)")
	c.Flags().BoolVar(&o.post, "post", false, "post the summary on the pull request (needs gh), updating tracelet's earlier comment")
	c.Flags().IntVar(&o.pr, "pr", 0, "the pull request number (default: the current branch's PR)")
	c.Flags().BoolVar(&o.hidePrompts, "hide-prompts", false, "leave out prompts and session labels")
	c.Flags().IntVar(&o.maxSteps, "max-steps", 30, "timeline rows per session")
	return c
}

func runPr(stdout, stderr io.Writer, o prOptions, args []string) error {
	repo, err := currentRepo()
	if err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()

	branch := snapshot.Branch(repo)
	var pr *ghPR
	if o.post || o.base == "" {
		pr = currentPR(repo, o.pr, branch) // nil without gh or a PR; fine unless posting
	}

	var sessions []*store.Session
	if len(args) > 0 {
		for _, a := range args {
			id, err := strconv.ParseInt(strings.TrimPrefix(a, "#"), 10, 64)
			if err != nil {
				return fmt.Errorf("%q is not a session ID", a)
			}
			s, err := st.Get(id)
			if err != nil {
				return fmt.Errorf("session %d: %w", id, err)
			}
			sessions = append(sessions, s)
		}
	} else {
		if branch == "" {
			return errors.New("HEAD is detached: check out the pull request's branch, or name the sessions (tracelet pr 12 14)")
		}
		base := o.base
		if base == "" && pr != nil {
			base = pr.BaseRefName
		}
		if base == "" {
			base = defaultBranch(repo)
		}
		if base == branch {
			return fmt.Errorf("you're on %s, the base branch: check out the pull request's branch, or name the sessions (tracelet pr 12 14)", branch)
		}
		all, err := st.List(repo, 1000)
		if err != nil {
			return err
		}
		sessions = prsummary.OnBranch(all, prsummary.Branch{Repo: repo, Name: branch, MergeBase: mergeBase(repo, base)})
		if len(sessions) == 0 {
			fmt.Fprintf(stderr, "tracelet: no sessions recorded on %s (since it forked from %s)\n", branch, base)
		}
	}

	reps := make([]*report.Report, 0, len(sessions))
	for _, s := range sessions {
		r, err := report.Load(st, s)
		if err != nil {
			return fmt.Errorf("session %d: %w", s.ID, err)
		}
		reps = append(reps, r)
	}
	md := prsummary.Markdown(reps, prsummary.Options{
		Branch: branch, Version: Version, HidePrompts: o.hidePrompts, MaxSteps: o.maxSteps,
	})

	sort.Slice(sessions, func(i, j int) bool { return sessions[i].ID < sessions[j].ID })
	ids := make([]string, len(sessions))
	for i, s := range sessions {
		ids[i] = strconv.FormatInt(s.ID, 10)
	}
	if !o.post {
		fmt.Fprint(stdout, md)
		if len(ids) > 0 {
			fmt.Fprintf(stderr, "\ntracelet: summarized %s. Post it on the PR with: tracelet pr --post\n", sessionList(ids))
		}
		return nil
	}
	if len(sessions) == 0 {
		return errors.New("nothing to post")
	}
	if pr == nil {
		if _, err := exec.LookPath("gh"); err != nil {
			return errors.New("--post needs the GitHub CLI (gh): https://cli.github.com, then `gh auth login`")
		}
		return fmt.Errorf("no pull request found for %s: open one (gh pr create) or pass --pr N", branch)
	}
	url, updated, err := postSummary(repo, pr.Number, md)
	if err != nil {
		return err
	}
	verb := "Posted"
	if updated {
		verb = "Updated"
	}
	fmt.Fprintf(stdout, "%s the summary of %s on PR %d: %s\n", verb, sessionList(ids), pr.Number, url)
	return nil
}

// sessionList is "session 4", "sessions 4 and 7", "sessions 4, 7 and 9".
func sessionList(ids []string) string {
	if len(ids) == 1 {
		return "session " + ids[0]
	}
	return "sessions " + strings.Join(ids[:len(ids)-1], ", ") + " and " + ids[len(ids)-1]
}

// defaultBranch is origin's default branch, else main or master.
func defaultBranch(repo string) string {
	if out, err := gitx.Run(repo, nil, nil, "symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimPrefix(strings.TrimSpace(out), "origin/")
	}
	for _, b := range []string{"main", "master"} {
		if _, err := gitx.Run(repo, nil, nil, "rev-parse", "--verify", "--quiet", b); err == nil {
			return b
		}
	}
	return "main"
}

// mergeBase is where HEAD forked from base, preferring origin's copy of
// base, which is the one the PR compares against. "" if unknown.
func mergeBase(repo, base string) string {
	for _, ref := range []string{"origin/" + base, base} {
		if out, err := gitx.Run(repo, nil, nil, "merge-base", "HEAD", ref); err == nil {
			return strings.TrimSpace(out)
		}
	}
	return ""
}

// ---- GitHub, through the gh CLI ----

// gh runs the GitHub CLI in dir. A variable so tests can fake it.
var gh = func(dir string, stdin []byte, args ...string) ([]byte, error) {
	c := exec.Command("gh", args...)
	c.Dir = dir
	if stdin != nil {
		c.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return out, fmt.Errorf("gh %s: %s", args[0], msg)
	}
	return out, nil
}

type ghPR struct {
	Number      int    `json:"number"`
	BaseRefName string `json:"baseRefName"`
}

// currentPR finds the pull request for the checked-out branch (or number,
// if non-zero). nil if gh is missing, not logged in, or there is none.
//
// `gh pr view` also finds PRs opened from forks, but it needs GitHub's
// GraphQL API, which some tokens can't use; the REST lookup is the fallback.
func currentPR(repo string, number int, branch string) *ghPR {
	args := []string{"pr", "view", "--json", "number,baseRefName"}
	if number > 0 {
		args = []string{"pr", "view", strconv.Itoa(number), "--json", "number,baseRefName"}
	}
	if out, err := gh(repo, nil, args...); err == nil {
		var pr ghPR
		if json.Unmarshal(out, &pr) == nil && pr.Number != 0 {
			return &pr
		}
	}

	const pick = `{number: .number, baseRefName: .base.ref}`
	var out []byte
	var err error
	switch {
	case number > 0:
		out, err = gh(repo, nil, "api", fmt.Sprintf("repos/{owner}/{repo}/pulls/%d", number), "--jq", pick)
	case branch != "":
		q := url.Values{"head": {"{owner}:" + branch}, "state": {"open"}}
		// gh fills in {owner}, so keep its braces out of the escaping.
		query := strings.ReplaceAll(q.Encode(), "%7Bowner%7D", "{owner}")
		out, err = gh(repo, nil, "api", "repos/{owner}/{repo}/pulls?"+query, "--jq", ".[0] | "+pick)
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	var pr ghPR
	if json.Unmarshal(out, &pr) != nil || pr.Number == 0 {
		return nil
	}
	return &pr
}

// postSummary creates tracelet's comment on the PR, or updates the one it
// posted before. It returns the comment's URL.
func postSummary(repo string, number int, md string) (url string, updated bool, err error) {
	login, err := gh(repo, nil, "api", "user", "--jq", ".login")
	if err != nil {
		return "", false, err
	}
	me := strings.TrimSpace(string(login))
	// Logins are letters, digits and hyphens, so quoting them in jq is safe.
	jq := fmt.Sprintf(`.[] | select(.user.login == %q) | select(.body | startswith(%q)) | .id`, me, prsummary.Marker)
	out, err := gh(repo, nil, "api", "--paginate", fmt.Sprintf("repos/{owner}/{repo}/issues/%d/comments", number), "--jq", jq)
	if err != nil {
		return "", false, err
	}
	var existing string
	if ids := strings.Fields(string(out)); len(ids) > 0 {
		existing = ids[len(ids)-1]
	}

	body, err := json.Marshal(map[string]string{"body": md})
	if err != nil {
		return "", false, err
	}
	args := []string{"api", "-X", "POST", fmt.Sprintf("repos/{owner}/{repo}/issues/%d/comments", number)}
	if existing != "" {
		args = []string{"api", "-X", "PATCH", "repos/{owner}/{repo}/issues/comments/" + existing}
	}
	args = append(args, "--input", "-", "--jq", ".html_url")
	out, err = gh(repo, body, args...)
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(string(out)), existing != "", nil
}
