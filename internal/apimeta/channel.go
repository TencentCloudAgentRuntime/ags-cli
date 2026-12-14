package apimeta

// Channel identifies a complete metadata projection.
type Channel string

const (
	Stable  Channel = "stable"
	Preview Channel = "preview"
)
