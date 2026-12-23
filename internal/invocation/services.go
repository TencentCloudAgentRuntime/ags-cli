package invocation

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// Bind injected services once, including calls made with a fresh context.
// SDK-backed services already know the scope if captured before Override.
func bindOverrides(d *command.Deps, sdk *controlplane.SDK) {
	scope := d.RedactScope
	if d.ControlPlane != nil && d.ControlPlane != sdk {
		d.ControlPlane = scopedPlane{d.ControlPlane, scope}
	}
	if connect := d.Sandbox; connect != nil {
		d.Sandbox = func(ctx context.Context, id string) (*sandbox.Clients, error) {
			return connect(redact.WithScope(ctx, scope), id)
		}
	}
	d.AcquireInstanceToken = bindToken(scope, d.AcquireInstanceToken)
	d.GetCachedTokenOrAcquire = bindToken(scope, d.GetCachedTokenOrAcquire)
	if d.Deployments != nil && d.Deployments != sdk {
		d.Deployments = deploymentService{d.Deployments, scope}
	}
}

// An injected control plane bypasses SDK.Call, but has the same contract.
type scopedPlane struct {
	command.ControlPlane
	scope *redact.SecretScope
}

func (p scopedPlane) Call(ctx context.Context, action string, params map[string]any) (apivalue.Object, error) {
	ctx = redact.WithScope(ctx, p.scope)
	result, err := p.ControlPlane.Call(ctx, action, params)
	if err == nil {
		controlplane.RegisterResponseCredential(ctx, action, result)
	}
	return result, err
}

// Overrides can return credentials acquired by another service or cache.
// Always register the value delivered to this caller in its own scope.
func bindToken(scope *redact.SecretScope, service func(context.Context, string) (string, error)) func(context.Context, string) (string, error) {
	if service == nil {
		return nil
	}
	return func(ctx context.Context, id string) (string, error) {
		ctx = redact.WithScope(ctx, scope)
		token, err := service(ctx, id)
		if err == nil {
			redact.Register(ctx, token)
		}
		return token, err
	}
}

type deploymentService struct {
	command.DeploymentPlane
	scope *redact.SecretScope
}

// TokenContext carries the same scope through asynchronous token refreshes.
func (d deploymentService) TokenContext(ctx context.Context) context.Context {
	return redact.WithScope(ctx, d.scope)
}

func (d deploymentService) GetDeploymentToken(ctx context.Context, id string) (apivalue.Object, error) {
	ctx = d.TokenContext(ctx)
	result, err := d.DeploymentPlane.GetDeploymentToken(ctx, id)
	if err == nil {
		redact.Register(ctx, result.String("Token"))
	}
	return result, err
}
