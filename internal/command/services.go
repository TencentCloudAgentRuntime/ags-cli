package command

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// directServices belongs to a reusable set of dependencies. Only a scope
// supplied by the caller can be inherited by an execution.
type directServices struct {
	scope    *redact.SecretScope
	implicit bool
}

type requestOwnerKey struct{}

// WithDirectScope makes standalone service calls safe before any command is
// running. The caller closes RedactScope after processing their diagnostics.
func (d Deps) WithDirectScope() Deps {
	if d.direct != nil || (d.UseProcessSecrets && d.RedactScope == nil) {
		return d
	}
	direct := &directServices{scope: d.RedactScope, implicit: d.RedactScope == nil}
	if direct.implicit {
		direct.scope = &redact.SecretScope{}
	}
	d.direct, d.RedactScope = direct, direct.scope
	return d.withServices(direct.context)
}

func (d *directServices) context(ctx context.Context) context.Context {
	// A callback captured from this same set of services participates in
	// the current invocation, including calls made from an overlay or renderer.
	if owner, ok := ctx.Value(requestOwnerKey{}).(*directServices); ok {
		if owner == d {
			return ctx
		}
		return redact.WithScope(ctx, d.scope)
	}
	return redact.WithDirectScope(ctx, d.scope)
}

// ForRequest selects the scope once and binds the handler and its services to
// it. A caller-owned scope is borrowed. Only a scope created here is closed.
func (d Deps) ForRequest(ctx context.Context, override func(*Deps)) (context.Context, Deps, func()) {
	owner := d.direct
	d.direct = nil
	scope := d.RedactScope
	if owner != nil && owner.implicit && scope == owner.scope {
		scope = nil
	}
	closeScope := func() {}
	if scope == nil && !d.UseProcessSecrets {
		scope = redact.Scope(ctx)
		if scope == nil {
			scope = &redact.SecretScope{}
			closeScope = scope.Close
		}
	}
	d.RedactScope = scope
	if override != nil {
		override(&d)
		d.RedactScope = scope
	}
	d = d.WithDefaults()
	if scope == nil {
		return ctx, d, closeScope
	}
	bind := func(ctx context.Context) context.Context {
		if ctx.Value(requestOwnerKey{}) != owner {
			ctx = context.WithValue(ctx, requestOwnerKey{}, owner)
		}
		return redact.WithScope(ctx, scope)
	}
	// Override callbacks can capture &d. Publish the bound services there too.
	d = d.withServices(bind)
	return bind(ctx), d, closeScope
}

type serviceContext func(context.Context) context.Context

func (d Deps) withServices(bind serviceContext) Deps {
	if connect := d.Sandbox; connect != nil {
		d.Sandbox = func(ctx context.Context, id string) (*sandbox.Clients, error) {
			return connect(bind(ctx), id)
		}
	}
	d.AcquireInstanceToken = bindToken(bind, d.AcquireInstanceToken)
	d.GetCachedTokenOrAcquire = bindToken(bind, d.GetCachedTokenOrAcquire)
	if prior, ok := d.Deployments.(deploymentService); ok {
		d.Deployments = prior.DeploymentPlane
	}
	if d.Deployments != nil {
		d.Deployments = deploymentService{d.Deployments, bind}
	}
	return d
}

// Overrides can return credentials acquired by another service or cache.
// Always register the value delivered to this caller in its own scope.
func bindToken(bind serviceContext, service func(context.Context, string) (string, error)) func(context.Context, string) (string, error) {
	if service == nil {
		return nil
	}
	return func(ctx context.Context, id string) (string, error) {
		ctx = bind(ctx)
		token, err := service(ctx, id)
		if err == nil {
			redact.Register(ctx, token)
		}
		return token, err
	}
}

type deploymentService struct {
	DeploymentPlane
	bind serviceContext
}

// TokenContext carries the same scope through asynchronous token refreshes.
func (d deploymentService) TokenContext(ctx context.Context) context.Context {
	return d.bind(ctx)
}

func (d deploymentService) GetDeploymentToken(ctx context.Context, id string) (apivalue.Object, error) {
	ctx = d.bind(ctx)
	result, err := d.DeploymentPlane.GetDeploymentToken(ctx, id)
	if err == nil {
		redact.Register(ctx, result.String("Token"))
	}
	return result, err
}
