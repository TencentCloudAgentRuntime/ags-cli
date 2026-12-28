package apicli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// ControlPlane is the minimal dependency required to execute a generated API
// command. Responses retain all fields returned by the service.
type ControlPlane = command.ControlPlane

// Executor sends generated API requests through the configured control plane.
// It is intentionally small because request assembly and rendering live in
// separate layers.
type Executor struct {
	desc         command.APIBinding
	controlPlane ControlPlane
}

// NewExecutor creates an executor for desc using controlPlane. A missing control
// plane is reported at execution time, so descriptors need no credentials.
func NewExecutor(desc command.APIBinding, controlPlane ControlPlane) *Executor {
	return &Executor{desc: desc, controlPlane: controlPlane}
}

// Execute sends request to the descriptor's API action and wraps the response.
func (e *Executor) Execute(ctx context.Context, request map[string]any) (*command.Result, error) {
	if e.controlPlane == nil {
		return nil, fmt.Errorf("apicli executor for %s requires command.Deps.ControlPlane", e.desc.Spec.ID)
	}
	response, err := e.controlPlane.Call(ctx, e.desc.Action, request)
	if err != nil {
		return nil, err
	}
	return &command.Result{
		Data: response,
		MetaExtra: map[string]any{
			"Action":       e.desc.Action,
			"RequestType":  e.desc.RequestType,
			"ResponseType": e.desc.ResponseType,
		},
	}, nil
}

// NewDef binds an API command without constructing runtime clients.
// Domain commands that need custom text rendering should use Handle or Mixed
// instead of wrapping NewDef.
func NewDef(desc command.APIBinding) command.Def {
	return command.Def{
		Spec:   desc.CommandSpec(),
		Groups: desc.Groups,
		API:    &desc,
		Source: command.SourceAPICli,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			builder := NewRequestBuilder(desc)
			executor := NewExecutor(desc, deps.ControlPlane)
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					apiReq, err := builder.Build(req)
					if err != nil {
						return nil, err
					}
					result, err := executor.Execute(ctx, apiReq)
					if err != nil || result == nil {
						return result, err
					}
					if result.Text == nil && result.TextErr == nil {
						data := result.Data
						// CLI Wrap prefers TextErr to propagate write and encode errors.
						// Keep Text for callers using the original callback.
						result.TextErr = func(w io.Writer) error { return renderJSON(w, data) }
						result.Text = func(w io.Writer) {
							_ = renderJSON(w, data)
						}
					}
					return result, nil
				}),
				// Call renderJSON directly instead of result.Text so ExecuteAndRender
				// callers preserve write errors rather than swallowing them.
				Renderer: command.RendererFunc(func(ctx context.Context, result *command.Result) error {
					if result == nil {
						return nil
					}
					return renderJSON(deps.IO.Out, result.Data)
				}),
			}, nil
		},
	}
}

func renderJSON(w io.Writer, data any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(data)
}

// Mixed keeps the generated binding available for validation and schema
// while allowing a domain to customize its public spec and handler.
func Mixed(api command.APIBinding, spec command.Spec, build func(command.Deps) (command.Runtime, error)) command.Def {
	return command.Def{Spec: spec, Groups: api.Groups, API: &api, Source: command.SourceMixedAPI, Build: build}
}

// Invocation supplies the generated request and execution steps to a domain handler.
type Invocation struct {
	Deps     command.Deps
	Builder  *RequestBuilder
	Executor *Executor
}

// Handle binds a mixed command whose handler needs no extra setup at build time.
func Handle(api command.APIBinding, spec command.Spec, run func(context.Context, command.Request, Invocation) (*command.Result, error)) command.Def {
	return Mixed(api, spec, func(deps command.Deps) (command.Runtime, error) {
		call := Invocation{Deps: deps.WithDefaults(), Builder: NewRequestBuilder(api), Executor: NewExecutor(api, deps.ControlPlane)}
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
			return run(ctx, req, call)
		})}, nil
	})
}

// Workflow binds a handwritten control-plane operation without a generated request.
func Workflow(spec command.Spec, groups []command.GroupSpec, run func(context.Context, command.Request, command.ControlPlane) (*command.Result, error)) command.Def {
	return command.Def{
		Spec: spec, Groups: groups, Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				return run(ctx, req, deps.ControlPlane)
			})}, nil
		},
	}
}
