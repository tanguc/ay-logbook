// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package archive

import "testing"

func TestReceiverFormat(t *testing.T) {
	if Format != "ay-logbook-v1" || SchemaVersion != 1 || PluginID != "archive" {
		t.Fatal("receiver and plugin identity contract changed")
	}
}

func TestKnownFormatAcceptsNewAndLegacyIDs(t *testing.T) {
	for _, id := range []string{"ay-logbook-v1", "tosun-logbook-v1"} {
		if !KnownFormat(id) {
			t.Fatalf("rejected %q", id)
		}
	}
	for _, id := range []string{"", "ay-logbook-v2", "tosun-logbook-v2", "AY-LOGBOOK-V1", " ay-logbook-v1", "logbook-v1"} {
		if KnownFormat(id) {
			t.Fatalf("accepted %q", id)
		}
	}
}
