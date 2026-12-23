package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cloudapi"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
)

// RawCallResult is the normalized response from a raw Cloud API call.
type RawCallResult struct {
	Response  any
	Warnings  []string
	MetaExtra map[string]any
}

// RawAPISender sends a raw signed API request and returns the response body.
type RawAPISender func(ctx context.Context, action, cloudEndpoint string, payload []byte) ([]byte, error)

// RawAPIClient executes raw Cloud API calls for the `agr api call` command.
type RawAPIClient struct {
	Config *config.Config
	Sender RawAPISender
}

// sendSignedJSON is the shared wire boundary. It leaves decoding, error
// classification and resource side effects to each caller.
func sendSignedJSON(ctx context.Context, action string, raw []byte, sender RawAPISender, cfg *config.Config) ([]byte, error) {
	if err := cfg.Validate(); err != nil {
		return nil, &InitializationError{err}
	}
	endpoint := cfg.ControlPlaneEndpoint()
	if sender != nil {
		return sender(ctx, action, endpoint, raw)
	}
	caller, err := cloudapi.NewWithToken(cfg.Auth.SecretID, cfg.Auth.SecretKey, cfg.Auth.Token, cfg.Region, endpoint)
	if err != nil {
		return nil, &InitializationError{err}
	}
	return caller.Call(ctx, action, raw)
}

// InitializationError distinguishes client setup from errors during a probe.
type InitializationError struct{ error }

func (e *InitializationError) Unwrap() error { return e.error }

// RawCall invokes action with raw JSON bytes and returns parsed response metadata.
func (c RawAPIClient) RawCall(ctx context.Context, action string, raw []byte) (*RawCallResult, error) {
	cfg := config.Resolve(c.Config)
	cloudEndpoint := cfg.ControlPlaneEndpoint()
	diagnose := client.CloudCallContextWithConfig(ctx, action, cfg)
	respBody, err := sendSignedJSON(ctx, action, raw, c.Sender, cfg)
	if err != nil {
		var initErr *InitializationError
		if errors.As(err, &initErr) {
			return nil, initErr.Unwrap()
		}
		return nil, diagnose(fmt.Errorf("api call %s: %w", action, err))
	}
	var parsed any
	decoder := json.NewDecoder(bytes.NewReader(respBody))
	decoder.UseNumber()
	if uerr := decoder.Decode(&parsed); uerr != nil {
		parsed = string(respBody)
	}
	return &RawCallResult{
		Response: parsed,
		Warnings: []string{
			fmt.Sprintf("agr api call: %s sent as raw payload via %s (%s/%s); this bypasses resource command mapping.", action, cloudEndpoint, cloudapi.Service, cloudapi.Version),
		},
		MetaExtra: map[string]any{
			"Action":        action,
			"Service":       cloudapi.Service,
			"ApiVersion":    cloudapi.Version,
			"RequestMode":   "raw_action_call",
			"CloudEndpoint": cloudEndpoint,
		},
	}, nil
}
