package cmd

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var updateReference = flag.Bool("update", false, "rewrite site/content/commands.json")

// The website's command reference is generated from the commands
// themselves. This fails when a command, flag or help text changes without
// the file being regenerated: run `make docs-ref` and commit the result.
func TestReference(t *testing.T) {
	refs := Reference()
	want, err := json.MarshalIndent(refs, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')

	path := filepath.Join("..", "site", "content", "commands.json")
	if *updateReference {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run `make docs-ref`)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is out of date: run `make docs-ref` and commit it", path)
	}

	seen := map[string]bool{}
	for _, r := range refs {
		if r.Short == "" {
			t.Errorf("%s has no short description", r.Path)
		}
		seen[r.Path] = true
	}
	for _, p := range []string{"tracelet run", "tracelet watch", "tracelet view", "tracelet hook install"} {
		if !seen[p] {
			t.Errorf("reference is missing %q", p)
		}
	}
}
