// Package controlplane adapts normalized command requests to TencentCloud AGS
// control-plane API calls.
package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// SDK executes contract-validated control-plane operations.
type SDK struct {
	Config *config.Config
	// RedactScope keeps credentials local to this invocation even when a
	// service callback starts with a fresh context.
	RedactScope *redact.SecretScope
	// UseProcessSecrets opts the single-run CLI into registering response
	// credentials even without a request scope. A scope always takes priority.
	UseProcessSecrets bool
	// The legacy disk cache is keyed only by instance ID. Isolated snapshots
	// must opt in explicitly to share it with the CLI.
	UseDiskCache bool
	// Contract and RawSender override metadata and transport in isolated tests.
	Contract   *apimeta.Spec
	RawSender  RawAPISender
	Warnf      func(format string, args ...any)
	cacheOnce  sync.Once
	tokenCache instanceTokenCache
}

type instanceTokenCache interface {
	Set(instanceID, accessToken string) error
	Delete(instanceID string) error
}

// TokenContext keeps token caches and refreshes in the same scope as Call,
// even when the caller uses a separate lifecycle context.
func (s *SDK) TokenContext(ctx context.Context) context.Context {
	return redact.WithScope(ctx, s.RedactScope)
}

// Call eagerly acquires a token for persistent instances, including clones,
// snapshot restores and debug instances. Cache failures never retry creation.
func (s *SDK) Call(ctx context.Context, action string, request map[string]any) (apivalue.Object, error) {
	ctx = s.TokenContext(ctx)
	response, err := s.invoke(ctx, action, request)
	if err != nil {
		return response, err
	}
	if redact.Scope(ctx) != nil || s.UseProcessSecrets {
		RegisterResponseCredential(ctx, action, response)
	}
	if action != "StartSandboxInstance" {
		return response, nil
	}
	instance := response.Object("Instance")
	id := instance.String("InstanceId")
	if id == "" {
		return nil, fmt.Errorf("no instance returned from API")
	}
	if instance.String("AuthMode") != "NONE" {
		if err := s.cacheResourceToken(ctx, id); err != nil {
			s.warnf("Warning: Failed to cache access token: %v\n", err)
		}
	}
	return response, nil
}

// RegisterResponseCredential records known credentials for diagnostics without
// changing command data. RawAPIClient bypasses mapped response handling.
func RegisterResponseCredential(ctx context.Context, action string, response apivalue.Object) {
	var fields []string
	switch action {
	case "AcquireSandboxInstanceToken":
		fields = []string{"Token", "TrafficToken"}
	case "AcquireDeploymentToken":
		fields = []string{"Token"}
	case "CreateAPIKey":
		fields = []string{"APIKey"}
	case "CreateWorkloadAccessTokenForUserId":
		fields = []string{"WorkloadAccessToken"}
	case "GetManagedSecret":
		fields = []string{"Secret"}
	case "AcquireOAuth2AccessToken":
		fields = []string{"AccessToken"}
	case "GetSkillPackageDownloadURL":
		fields = []string{"DownloadURL"}
	case "GetSkillPackageUploadURL", "CreateRegistryRecord", "UpdateRegistryRecord":
		fields = []string{"UploadURL"}
	}
	for _, field := range fields {
		redact.Register(ctx, response.String(field))
	}
}

// StartTemporaryInstance defers token acquisition to the overlay's connection
// step. Its cleanup sends StopSandboxInstance directly without cache eviction.
func (s *SDK) StartTemporaryInstance(ctx context.Context, request map[string]any) (string, error) {
	response, err := s.invoke(ctx, "StartSandboxInstance", request)
	if err != nil {
		return "", err
	}
	id := response.Object("Instance").String("InstanceId")
	if id == "" {
		return "", fmt.Errorf("StartSandboxInstance returned no instance id")
	}
	return id, nil
}

func (s *SDK) invoke(ctx context.Context, action string, request map[string]any) (apivalue.Object, error) {
	var contract interface {
		ValidateRequest(string, map[string]any) error
	}
	var official bool
	if s.Contract != nil {
		_, official = s.Contract.Actions[action]
		contract = s.Contract
	} else {
		_, official = apimeta.Get().Action(action)
		contract = apimeta.Get()
	}
	if !official {
		contract = apimeta.WorkflowSpec()
	}
	if request == nil {
		request = map[string]any{}
	}
	if err := contract.ValidateRequest(action, request); err != nil {
		hint := "Use agr schema for the active channel's fields."
		return nil, output.NewUsageError("INVALID_REQUEST_JSON", fmt.Sprintf("%s request does not match %s contract: %v", action, apimeta.ActiveChannel(), err), hint)
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	cfg := config.Resolve(s.Config)
	diagnose := client.CloudCallContextWithConfig(ctx, action, cfg)
	body, err := sendSignedJSON(ctx, action, raw, s.RawSender, cfg)
	if err != nil {
		var initErr *InitializationError
		if errors.As(err, &initErr) {
			return nil, err
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		} else {
			err = fmt.Errorf("api call %s: %w", action, err)
		}
		return nil, client.ClassifyErrorWithConfig(diagnose(err), cfg)
	}
	var envelope struct{ Response apivalue.Object }
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return nil, fmt.Errorf("%s: invalid response: %w", action, err)
	}
	response := envelope.Response
	if response == nil {
		return nil, fmt.Errorf("%s: response has no Response object", action)
	}
	if rawFailure, ok := response["Error"].(map[string]any); ok {
		failure := apivalue.Object(rawFailure)
		if code := failure.String("Code"); code != "" {
			cause := sdkerrors.NewTencentCloudSDKError(code, failure.String("Message"), response.String("RequestId"))
			return nil, client.ClassifyCloudErrorWithConfig(diagnose(cause), cfg)
		}
	}
	if !official {
		delete(response, "RequestId")
	}
	return response, nil
}

// DeleteTool deletes a sandbox tool by ID.
func (s *SDK) DeleteTool(ctx context.Context, toolID string) error {
	_, err := s.Call(ctx, "DeleteSandboxTool", map[string]any{"ToolId": toolID})
	return err
}

func (s *SDK) GetTool(ctx context.Context, toolID string) (apivalue.Object, error) {
	return s.getResource(ctx, "DescribeSandboxToolList", map[string]any{"ToolIds": []string{toolID}}, "SandboxToolSet", "TOOL_NOT_FOUND", toolID)
}

func (s *SDK) DeleteInstance(ctx context.Context, instanceID string) error {
	if _, err := s.Call(ctx, "StopSandboxInstance", map[string]any{"InstanceId": instanceID}); err != nil {
		return err
	}
	if cache := s.cache(); cache != nil {
		_ = cache.Delete(instanceID)
	}
	return nil
}

func (s *SDK) GetInstance(ctx context.Context, instanceID string) (apivalue.Object, error) {
	return s.getResource(ctx, "DescribeSandboxInstanceList", map[string]any{"InstanceIds": []string{instanceID}}, "InstanceSet", "INSTANCE_NOT_FOUND", instanceID)
}

func (s *SDK) GetDeployment(ctx context.Context, deploymentID string) (apivalue.Object, error) {
	response, err := s.Call(ctx, "DescribeDeployment", map[string]any{"DeploymentId": deploymentID})
	if err != nil {
		return nil, err
	}
	if response["Deployment"] == nil {
		// Deletion polling treats a null deployment like the API's exact not-found error.
		return nil, client.ClassifyCloudErrorWithConfig(sdkerrors.NewTencentCloudSDKError(
			"ResourceNotFound.Deployment", fmt.Sprintf("resource not found: %s", deploymentID), response.String("RequestId")), s.Config)
	}
	deployment := response.Object("Deployment")
	if deployment == nil {
		return nil, fmt.Errorf("DescribeDeployment: invalid Deployment object")
	}
	if deployment.String("DeploymentId") == "" {
		return nil, fmt.Errorf("DescribeDeployment: resource is missing DeploymentId")
	}
	return deployment, nil
}

// GetDeploymentToken retains the SDK-independent complete response in memory.
func (s *SDK) GetDeploymentToken(ctx context.Context, deploymentID string) (apivalue.Object, error) {
	return s.Call(ctx, "AcquireDeploymentToken", map[string]any{"DeploymentId": deploymentID})
}

// IsDeploymentNotFound reports only the exact structured API terminal used by
// asynchronous Deployment deletion.
func (s *SDK) IsDeploymentNotFound(err error) bool {
	var cliErr *output.CLIError
	return errors.As(err, &cliErr) && cliErr.Failure != nil && cliErr.Failure.Code == "ResourceNotFound.Deployment"
}

// IsNotFound reports whether err represents a structured not-found failure.
func (s *SDK) IsNotFound(err error) bool {
	var cliErr *output.CLIError
	if errors.As(err, &cliErr) {
		return cliErr.Failure != nil && cliErr.Failure.Kind == output.KindNotFound
	}
	return false
}

func (s *SDK) cache() instanceTokenCache {
	s.cacheOnce.Do(func() {
		if s.tokenCache != nil || (s.Config != nil && !s.UseDiskCache) {
			return
		}
		cache, err := token.NewCache()
		if err != nil {
			s.warnf("Warning: Failed to initialize token cache: %v\n", err)
			return
		}
		s.tokenCache = cache
	})
	return s.tokenCache
}

func (s *SDK) cacheResourceToken(ctx context.Context, id string) error {
	cache := s.cache()
	if cache == nil {
		return nil
	}
	accessToken, err := s.AcquireInstanceToken(ctx, id)
	if err != nil {
		return err
	}
	return cache.Set(id, accessToken)
}

// AcquireInstanceToken validates the control-plane response before any caller
// can cache the token or use it to construct a data-plane URL.
func (s *SDK) AcquireInstanceToken(ctx context.Context, id string) (string, error) {
	response, err := s.Call(ctx, "AcquireSandboxInstanceToken", map[string]any{"InstanceId": id})
	if err != nil {
		return "", err
	}
	accessToken, ok := response["Token"].(string)
	if !ok || strings.TrimSpace(accessToken) == "" {
		return "", output.NewCLIError(&output.Failure{
			Code: "INTERNAL_ERROR", Kind: output.KindGenericError,
			Message: "AcquireSandboxInstanceToken returned a missing, empty or invalid Token",
			Hint:    "Check the instance authentication mode and control-plane endpoint.",
		})
	}
	return accessToken, nil
}

func (s *SDK) warnf(format string, args ...any) {
	if s.Warnf != nil {
		s.Warnf(format, args...)
	}
}

func (s *SDK) getResource(ctx context.Context, action string, request map[string]any, field, notFound, id string) (apivalue.Object, error) {
	response, err := s.Call(ctx, action, request)
	if err != nil {
		return nil, err
	}
	resources := response.Objects(field)
	if response[field] != nil && resources == nil {
		return nil, fmt.Errorf("%s: invalid %s array", action, field)
	}
	if len(resources) == 0 {
		return nil, output.NewNotFoundError(notFound, fmt.Sprintf("resource not found: %s", id), "List resources to find an available ID.")
	}
	resource := resources[0]
	if resource == nil {
		return nil, fmt.Errorf("%s: null resource", action)
	}
	idField := map[string]string{"InstanceSet": "InstanceId", "SandboxToolSet": "ToolId"}[field]
	if resource.String(idField) == "" {
		return nil, fmt.Errorf("%s: resource is missing %s", action, idField)
	}
	return resource, nil
}
