package apimeta

// Channel identifies a complete metadata projection.
type Channel string

const PreviewHint = "Enable preview commands and fields with --preview or AGR_PREVIEW=1."

const (
	Stable  Channel = "stable"
	Preview Channel = "preview"
)
