package sessionlog

import (
	"cmp"
	"context"
	"time"

	agentwire "github.com/trebi-ai/agent-wire"
	"github.com/trebi-ai/agent-wire/shellcmd"
)

// unit is one place to read: a file path for a history file, or an
// agent-wire transcript for a session kind.
type unit struct {
	path string
	tr   agentwire.Transcript
}

// wireLog reads the stored sessions of one harness through agent-wire.
type wireLog struct{ h agentwire.Harness }

func (w wireLog) units(root Root, since time.Time) ([]unit, error) {
	ts, err := agentwire.ListTranscripts(w.h, root.Path, since)
	if err != nil {
		return nil, err
	}
	out := make([]unit, len(ts))
	for i, t := range ts {
		out[i] = unit{path: t.Path, tr: t}
	}
	return out, nil
}

func (w wireLog) read(ctx context.Context, u unit, fn func(Call)) (int, error) {
	t := u.tr
	read, err := agentwire.ReadTranscript(ctx, t, agentwire.TranscriptCursor{},
		agentwire.TranscriptOptions{Final: true, Only: []agentwire.ToolKind{agentwire.ToolExec}})
	if err != nil {
		// A format error goes to Stats.BadFiles through the error.
		return 0, err
	}
	for _, ev := range read.Events {
		// ev.Command and ev.Dir are deprecated copies of the tool call.
		if ev.Tool == nil || ev.Tool.Command == "" {
			continue
		}
		fn(Call{
			Session: cmp.Or(t.Parent, read.Info.ID),
			Origin:  read.Info.Origin,
			Dir:     cmp.Or(ev.Tool.Dir, read.Info.Cwd),
			Time:    cmp.Or(ev.Start, ev.At),
			Script:  shellcmd.Script(ev.Tool.Command),
		})
	}
	return 0, nil
}
