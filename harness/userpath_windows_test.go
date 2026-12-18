//go:build windows

package harness

import "testing"

func TestBroadcastNoError(t *testing.T) {
	if err := broadcastSettingChange(); err != nil {
		t.Fatal(err)
	}
}
