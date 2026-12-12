//go:build linux || darwin

// relay-release is invoked through an owner-installed SSH forced command. It
// accepts one signed resource operation on stdin, never a caller shell command.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"relay/internal/deployment"
	"relay/internal/model"
)

func main() {
	configPath := flag.String("config", "/etc/relay/release.json", "owner-installed deployment node configuration")
	flag.Parse()
	if err := run(*configPath); err != nil {
		_ = json.NewEncoder(os.Stdout).Encode(model.DeploymentReply{Error: err.Error()})
		os.Exit(1)
	}
}

func run(path string) error {
	config, err := deployment.LoadNodeConfig(path)
	if err != nil {
		return fmt.Errorf("deployment node configuration is unavailable: %w", err)
	}
	node, err := deployment.NewNode(config)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 1<<20))
	decoder.DisallowUnknownFields()
	var envelope model.DeploymentEnvelope
	if err := decoder.Decode(&envelope); err != nil {
		return fmt.Errorf("invalid deployment envelope")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("deployment envelope has trailing data")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	reply, err := node.Execute(ctx, envelope)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(reply)
}
