package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

func TestTerminalAskerYes(t *testing.T) {
	t.Parallel()
	a := &terminalAsker{in: strings.NewReader(""), out: &bytes.Buffer{}, yes: true}
	ok, err := a.Confirm(t.Context(), toolbed.Question{Kind: toolbed.AskPurge, Text: "x?"})
	if err != nil || !ok {
		t.Fatalf("Confirm = %v, %v", ok, err)
	}
	keys, err := a.Choose(t.Context(), toolbed.Question{Kind: toolbed.AskImport, Multi: true}, []toolbed.Option{
		{Key: "a", Selected: true}, {Key: "b"}, {Key: "c", Selected: true}})
	if err != nil || strings.Join(keys, ",") != "a,c" {
		t.Fatalf("Choose = %q, %v", keys, err)
	}
	if _, err := a.Secret(t.Context(), toolbed.Question{Kind: toolbed.AskPurge}); !errors.Is(err, toolbed.ErrNeedsAnswer) {
		t.Fatalf("Secret = %v, want ErrNeedsAnswer", err)
	}
}
