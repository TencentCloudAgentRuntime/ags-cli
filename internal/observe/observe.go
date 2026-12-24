// Package observe reports request-local progress without carrying payloads.
package observe

import "context"

type Phase string

const (
	Started         Phase = "Started"
	WaitPoll        Phase = "WaitPoll"
	WaitThrottled   Phase = "WaitThrottled"
	PageFetched     Phase = "PageFetched"
	TransferRead    Phase = "TransferRead"
	TransferSent    Phase = "TransferSent"
	TransferWritten Phase = "TransferWritten"
	ExecProgress    Phase = "ExecProgress"
	Cleanup         Phase = "Cleanup"
	Completed       Phase = "Completed"
)

type Event struct {
	Phase Phase
	Count int64
}
type Observer func(Event)
type key struct{}

func WithObserver(ctx context.Context, o Observer) context.Context {
	if o == nil {
		return ctx
	}
	return context.WithValue(ctx, key{}, o)
}

func Emit(ctx context.Context, phase Phase, count int64) {
	if ctx == nil || ctx.Err() != nil {
		return
	}
	if o, ok := ctx.Value(key{}).(Observer); ok {
		o(Event{phase, count})
	}
}
