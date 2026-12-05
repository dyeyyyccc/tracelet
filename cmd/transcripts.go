package cmd

import (
	"errors"
	"sort"

	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// collectTranscripts finds the transcripts covering a finished session,
// saves them with their actions, and returns the merged actions in time
// order plus non-fatal warnings. eventsFile may be "". keep, if set, selects
// already-saved transcripts (by agent) to carry over instead of replacing.
func collectTranscripts(st *store.Store, s *store.Session, eventsFile string,
	keep func(agent string) bool) ([]store.Action, []string, error) {

	if s.EndedAt == nil {
		return nil, nil, errors.New("session did not finish recording")
	}
	readers := []transcript.Reader{transcript.ClaudeCode{}}
	if eventsFile != "" {
		readers = append(readers, transcript.Events{File: eventsFile})
	}
	w := transcript.Window{Repo: s.Repo, Start: s.StartedAt, End: *s.EndedAt}
	found, errs := transcript.Collect(w, readers...)

	var warnings []string
	for _, err := range errs {
		warnings = append(warnings, err.Error())
	}

	var ts []store.Transcript
	var actions []store.Action
	if keep != nil {
		oldTs, err := st.Transcripts(s.ID)
		if err != nil {
			return nil, warnings, err
		}
		oldActions, err := st.Actions(s.ID)
		if err != nil {
			return nil, warnings, err
		}
		for _, t := range oldTs {
			if keep(t.Agent) {
				ts = append(ts, t)
			}
		}
		for _, a := range oldActions {
			if keep(a.Agent) {
				actions = append(actions, a)
			}
		}
	}

	newTs, newActions := toStore(found)
	ts, actions = append(ts, newTs...), append(actions, newActions...)
	sortActions(actions)
	if err := st.SaveTranscripts(s.ID, ts, actions); err != nil {
		return nil, warnings, err
	}
	return actions, warnings, nil
}

// toStore converts parsed transcripts to what the store saves.
func toStore(found []*transcript.Transcript) ([]store.Transcript, []store.Action) {
	var ts []store.Transcript
	var actions []store.Action
	for _, t := range found {
		ts = append(ts, store.Transcript{
			Agent: t.Agent, File: t.File, Models: t.Models, CostUSD: t.CostUSD,
			Input: t.Usage.Input, Output: t.Usage.Output, CacheRead: t.Usage.CacheRead, CacheWrite: t.Usage.CacheWrite,
		})
		for _, a := range t.Actions {
			actions = append(actions, store.Action{
				Agent: t.Agent, At: a.At, Kind: a.Kind, Tool: a.Tool, Summary: a.Summary, Path: a.Path,
				Failed: a.Failed, ExitCode: a.ExitCode, Duration: a.Duration, Output: a.Output, Subagent: a.Subagent,
				InputTokens: a.InputTokens, OutputTokens: a.OutputTokens,
				CacheReadTokens: a.CacheReadTokens, CacheWriteTokens: a.CacheWriteTokens, CostUSD: a.CostUSD,
			})
		}
	}
	return ts, actions
}

// sortActions orders actions by time and numbers them as SaveTranscripts does.
func sortActions(actions []store.Action) {
	sort.SliceStable(actions, func(i, j int) bool { return actions[i].At.Before(actions[j].At) })
	for i := range actions {
		actions[i].Seq = i + 1
	}
}

func countKind(actions []store.Action, kind string) int {
	n := 0
	for _, a := range actions {
		if a.Kind == kind {
			n++
		}
	}
	return n
}
