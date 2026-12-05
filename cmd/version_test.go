package cmd

import (
	"runtime/debug"
	"testing"
)

func TestModuleVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v0.1.0":                               "v0.1.0", // go install ...@v0.1.0
		"v0.1.1-0.20261205010203-3761c43aa1b2": "v0.1.1-0.20261205010203-3761c43aa1b2",
		"(devel)":                              "dev",
		"":                                     "dev",
	} {
		info := &debug.BuildInfo{Main: debug.Module{Path: "github.com/dyeyyyccc/tracelet", Version: in}}
		if got := moduleVersion(info, "dev"); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
