package toolbed

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEvents(t *testing.T) {
	t.Parallel()
	m := newPlanMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n  sling:\n")
	var got []Event
	b := m.open(Options{Events: func(e Event) { got = append(got, e) }})
	rep, err := b.Sync(t.Context(), SyncOptions{Tools: []string{"jq", "sling"}, Locked: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 2 {
		t.Fatalf("results = %+v", rep.Results)
	}
	if len(got) != 4 {
		t.Fatalf("events = %+v", got)
	}
	for i, r := range rep.Results {
		step, done := got[2*i], got[2*i+1]
		if step.Kind != EventStep || done.Kind != EventDone || step.Tool != r.Step.Tool || done.Tool != r.Step.Tool ||
			step.Command != "sync" || done.Command != "sync" || step.Part != PartCommands || done.Part != PartCommands {
			t.Fatalf("events for %s = %+v %+v", r.Step.Tool, step, done)
		}
		if step.At.IsZero() || done.At.IsZero() {
			t.Fatal("event has no time")
		}
	}
	b2 := m.open(Options{})
	if _, err := b2.Sync(t.Context(), SyncOptions{Tools: []string{"jq"}, DryRun: true}); err != nil {
		t.Fatal(err)
	}
}

// TestEventContract reads each sample of the event contract as an Event.
func TestEventContract(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("contract", "event.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&events); err != nil {
		t.Fatalf("decode the event contract: %v", err)
	}
	kinds := map[EventKind]bool{}
	for _, e := range events {
		if e.At.IsZero() {
			t.Errorf("the sample %+v has no time", e)
		}
		kinds[e.Kind] = true
	}
	want := []EventKind{EventStep, EventDone, EventProgress, EventNote, EventWarn, EventSkillChanged, EventMCPPlaced,
		EventInstructionPlaced, EventSetExport, EventSetAdd, EventSetRemove, EventLoginStart, EventLoginDone}
	for _, kind := range want {
		if !kinds[kind] {
			t.Errorf("the event contract has no %s sample", kind)
		}
	}
	if len(kinds) != len(want) {
		t.Errorf("the event contract has %d kinds, want %d", len(kinds), len(want))
	}
}
