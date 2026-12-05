package archive

import "testing"

func TestReceiverFormat(t *testing.T) {
	if Format != "tosun-logbook-v1" || SchemaVersion != 1 || PluginID != "archive" {
		t.Fatal("receiver and plugin identity contract changed")
	}
}
