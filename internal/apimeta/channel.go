package apimeta

// Channel identifies a complete metadata projection, not a runtime feature flag.
type Channel string

const (
	Stable  Channel = "stable"
	Preview Channel = "preview"
)
