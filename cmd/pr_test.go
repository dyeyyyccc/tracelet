package cmd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dyeyyyccc/tracelet/internal/prsummary"
)

// fakeGitHub stands in for the gh CLI: one PR with a list of comments.
type fakeGitHub struct {
	t        *testing.T
	me       string
	comments []fakeComment
	calls    []string
}

type fakeComment struct {
	id    int
	login string
	body  string
}

func (f *fakeGitHub) run(dir string, stdin []byte, args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	join := strings.Join(args, " ")
	switch {
	case join == "pr view --json number,baseRefName":
		return []byte(`{"number":5,"baseRefName":"main"}`), nil
	case join == "api user --jq .login":
		return []byte(f.me + "\n"), nil
	case strings.HasPrefix(join, "api --paginate repos/{owner}/{repo}/issues/5/comments --jq "):
		// Evaluate the jq filter's two conditions by hand.
		jq := args[len(args)-1]
		if !strings.Contains(jq, fmt.Sprintf("%q", f.me)) || !strings.Contains(jq, fmt.Sprintf("%q", prsummary.Marker)) {
			f.t.Fatalf("unexpected jq filter: %s", jq)
		}
		var ids []string
		for _, c := range f.comments {
			if c.login == f.me && strings.HasPrefix(c.body, prsummary.Marker) {
				ids = append(ids, fmt.Sprint(c.id))
			}
		}
		return []byte(strings.Join(ids, "\n")), nil
	case strings.HasPrefix(join, "api -X POST repos/{owner}/{repo}/issues/5/comments --input - --jq .html_url"):
		var body struct{ Body string }
		if err := json.Unmarshal(stdin, &body); err != nil {
			f.t.Fatal(err)
		}
		id := 100 + len(f.comments)
		f.comments = append(f.comments, fakeComment{id: id, login: f.me, body: body.Body})
		return []byte(fmt.Sprintf("https://github.com/o/r/pull/5#issuecomment-%d\n", id)), nil
	case strings.HasPrefix(join, "api -X PATCH repos/{owner}/{repo}/issues/comments/"):
		var body struct{ Body string }
		if err := json.Unmarshal(stdin, &body); err != nil {
			f.t.Fatal(err)
		}
		var id int
		fmt.Sscanf(strings.TrimPrefix(args[3], "repos/{owner}/{repo}/issues/comments/"), "%d", &id)
		for i := range f.comments {
			if f.comments[i].id == id {
				if f.comments[i].login != f.me {
					f.t.Fatalf("edited someone else's comment %d", id)
				}
				f.comments[i].body = body.Body
				return []byte(fmt.Sprintf("https://github.com/o/r/pull/5#issuecomment-%d\n", id)), nil
			}
		}
		return nil, fmt.Errorf("no comment %d", id)
	}
	f.t.Fatalf("unexpected gh call: gh %s", join)
	return nil, nil
}

func TestPostSummaryCreatesThenUpdates(t *testing.T) {
	f := &fakeGitHub{t: t, me: "dev", comments: []fakeComment{
		{id: 1, login: "reviewer", body: "LGTM"},
		{id: 2, login: "someone-else", body: prsummary.Marker + "\ntheir own tracelet summary"},
	}}
	old := gh
	gh = f.run
	defer func() { gh = old }()

	pr := currentPR(t.TempDir(), 0, "feature")
	if pr == nil || pr.Number != 5 || pr.BaseRefName != "main" {
		t.Fatalf("currentPR: %+v", pr)
	}

	url, updated, err := postSummary("/repo", 5, prsummary.Marker+"\nfirst")
	if err != nil || updated || url != "https://github.com/o/r/pull/5#issuecomment-102" {
		t.Fatalf("first post: %q %v %v", url, updated, err)
	}
	url, updated, err = postSummary("/repo", 5, prsummary.Marker+"\nsecond")
	if err != nil || !updated || url != "https://github.com/o/r/pull/5#issuecomment-102" {
		t.Fatalf("second post should update: %q %v %v", url, updated, err)
	}
	if len(f.comments) != 3 || f.comments[2].body != prsummary.Marker+"\nsecond" || f.comments[1].body != prsummary.Marker+"\ntheir own tracelet summary" {
		t.Fatalf("comments: %+v", f.comments)
	}
}

func TestCurrentPRWithoutGh(t *testing.T) {
	old := gh
	gh = func(string, []byte, ...string) ([]byte, error) { return nil, fmt.Errorf("gh: not found") }
	defer func() { gh = old }()
	if pr := currentPR(t.TempDir(), 0, "feature"); pr != nil {
		t.Fatalf("got %+v", pr)
	}
}

// Without GraphQL (gh pr view fails), the PR is found through REST.
func TestCurrentPRFallsBackToREST(t *testing.T) {
	var calls []string
	old := gh
	gh = func(_ string, _ []byte, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch {
		case args[0] == "pr":
			return nil, fmt.Errorf("gh pr: GraphQL is not available")
		case args[1] == "repos/{owner}/{repo}/pulls?head={owner}%3Afix%2Fa%26b&state=open":
			return []byte(`{"number":9,"baseRefName":"develop"}`), nil
		case args[1] == "repos/{owner}/{repo}/pulls/12":
			return []byte(`{"number":12,"baseRefName":"main"}`), nil
		}
		return []byte("null"), nil
	}
	defer func() { gh = old }()

	if pr := currentPR(t.TempDir(), 0, "fix/a&b"); pr == nil || pr.Number != 9 || pr.BaseRefName != "develop" {
		t.Fatalf("by branch: %+v (calls %q)", pr, calls)
	}
	if pr := currentPR(t.TempDir(), 12, "whatever"); pr == nil || pr.Number != 12 {
		t.Fatalf("by number: %+v (calls %q)", pr, calls)
	}
	if pr := currentPR(t.TempDir(), 0, "no-pr"); pr != nil {
		t.Fatalf("no PR: %+v", pr)
	}
}
