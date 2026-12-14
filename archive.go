package archive

// Format is the id the sender writes in every delivery header
const Format = "ay-logbook-v1"

// LegacyFormat is the id older senders wrote; readers accept both
const LegacyFormat = "tosun-logbook-v1"

const SchemaVersion = 1
const PluginID = "archive"

// KnownFormat reports whether a reader should accept a delivery header id
func KnownFormat(id string) bool {
	return id == Format || id == LegacyFormat
}
