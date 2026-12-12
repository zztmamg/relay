package deployment

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"relay/internal/model"
)

// The host configuration is private and provisioned by the resource owner.
// Only Binding is exposed to tasks; SSH authority and the signing key are not.
type Endpoint struct {
	Binding model.DeploymentResource `json:"binding"`
	Host    string                   `json:"host"`
	Helper  string                   `json:"helper"`
	Config  string                   `json:"config"`
}

type ControlConfig struct {
	PrivateKey ed25519.PrivateKey `json:"private_key"`
	Endpoints  []Endpoint         `json:"endpoints"`
}

type Caller interface {
	Resources() []model.DeploymentResource
	Call(context.Context, model.DeploymentRequest) (model.DeploymentReply, error)
}

type Client struct{ config ControlConfig }

type limitedOutput struct{ bytes.Buffer }

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 8<<20 {
		return 0, errors.New("deployment response exceeds limit")
	}
	return b.Buffer.Write(p)
}

func LoadClient(path string) (*Client, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("deployment control configuration requires a private regular file")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var config ControlConfig
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, errors.New("invalid deployment control configuration")
	}
	return NewClient(config)
}

func NewClient(config ControlConfig) (*Client, error) {
	if len(config.PrivateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("deployment signing key is unavailable")
	}
	seen := map[string]bool{}
	for _, endpoint := range config.Endpoints {
		binding := endpoint.Binding
		if !identifier.MatchString(binding.ID) || seen[binding.ID] || !identifier.MatchString(binding.ProjectID) || !identifier.MatchString(binding.NodeID) || binding.Revision < 1 || (binding.Kind != "systemd" && binding.Kind != "compose") {
			return nil, errors.New("invalid deployment resource binding")
		}
		if !identifier.MatchString(endpoint.Host) || !filepath.IsAbs(endpoint.Helper) || !filepath.IsAbs(endpoint.Config) || strings.ContainsAny(endpoint.Helper+endpoint.Config, "\r\n\x00") {
			return nil, errors.New("deployment endpoint requires an explicit SSH host and absolute helper/config paths")
		}
		seen[binding.ID] = true
	}
	return &Client{config: config}, nil
}

func (c *Client) Resources() []model.DeploymentResource {
	resources := make([]model.DeploymentResource, 0, len(c.config.Endpoints))
	for _, endpoint := range c.config.Endpoints {
		binding := endpoint.Binding
		binding.Approvers = append([]string(nil), binding.Approvers...)
		resources = append(resources, binding)
	}
	return resources
}

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }

func (c *Client) Call(ctx context.Context, request model.DeploymentRequest) (model.DeploymentReply, error) {
	var endpoint *Endpoint
	for i := range c.config.Endpoints {
		if c.config.Endpoints[i].Binding.ID == request.ResourceID {
			endpoint = &c.config.Endpoints[i]
			break
		}
	}
	if endpoint == nil || endpoint.Binding.Revision != request.ResourceRevision {
		return model.DeploymentReply{}, errors.New("deployment endpoint version is unavailable")
	}
	envelope, err := Sign(c.config.PrivateKey, request)
	if err != nil {
		return model.DeploymentReply{}, err
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		return model.DeploymentReply{}, err
	}
	ctx, cancel := context.WithDeadline(ctx, request.ExpiresAt)
	defer cancel()
	command := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=15", "--", endpoint.Host, shellQuote(endpoint.Helper)+" --config "+shellQuote(endpoint.Config))
	command.Stdin = bytes.NewReader(body)
	var output limitedOutput
	command.Stdout = &output
	runErr := command.Run()
	var reply model.DeploymentReply
	if json.Unmarshal(output.Bytes(), &reply) != nil {
		return reply, errors.New("deployment node receipt is unavailable; reconcile before retrying")
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	if runErr != nil {
		return reply, errors.New("deployment connection ended without a confirmed result")
	}
	if reply.Manifest == nil && reply.Receipt == nil {
		return reply, errors.New("deployment node returned an empty receipt")
	}
	return reply, nil
}
