package cmd

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAlertSink(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")

	for _, spec := range []string{"off", "none", ""} {
		if sink, err := alertSink(spec, time.Now()); sink != nil || err != nil {
			t.Errorf("%q: want off, got %v, %v", spec, sink != nil, err)
		}
	}
	for _, spec := range []string{"stderr", "auto", "stderr, off"} {
		if sink, err := alertSink(spec, time.Now()); sink == nil || err != nil {
			t.Errorf("%q: want a sink, got %v", spec, err)
		}
	}
	if _, err := alertSink("loud", time.Now()); err == nil || !strings.Contains(err.Error(), `unknown value "loud"`) {
		t.Errorf("got %v", err)
	}
	if runtime.GOOS == "linux" {
		if _, err := alertSink("notify", time.Now()); err == nil {
			t.Error("notify without a display should fail")
		}
	}
}

func TestAppleScriptString(t *testing.T) {
	if got := appleScriptString(`say "hi" \ bye`); got != `"say \"hi\" \\ bye"` {
		t.Errorf("got %s", got)
	}
}
