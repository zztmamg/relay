// relay is the runnable desktop control plane. It intentionally wires only
// authentication, the shared engine, HTTP, and the optional official IM
// bridge; business behavior remains in internal/engine.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"relay/internal/deployment"
	"relay/internal/engine"
	"relay/internal/execnode"
	"relay/internal/httpapi"
	"relay/internal/im"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/native"
	"relay/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "project" {
		if err := projectCommand(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fatal(err)
		}
		return
	}
	cfg := httpapi.ConfigFromEnv()
	dsn := os.Getenv("RELAY_DB_DSN")
	if dsn == "" {
		dsn = "postgres://relay@localhost:5432/relay_mvp?sslmode=disable"
	}
	// Own the database before opening (and normalizing) connection files or
	// creating any runtime. Offline backups use the same writer lease.
	st, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		fatal(err)
	}
	defer st.Close()
	// New installations use only the current record schema.
	data, err := st.WorkingSet(ctx)
	if err != nil {
		fatal(err)
	}
	if !data.Orchestration.LegacyRetired {
		data.Orchestration = model.Orchestration{NewTasks: model.EngineDSH, LegacyRetired: true, ActivatedBy: "installation", ActivatedAt: time.Now().UTC()}
		data.Revision++
		if err := st.Save(ctx, data, nil); err != nil {
			fatal(err)
		}
	}
	configDir := os.Getenv("RELAY_CONFIG_DIR")
	if configDir == "" {
		configDir = "data/mvp/config"
	}
	connections, err := localconfig.Open(configDir)
	if err != nil {
		fatal(err)
	}
	runner := execnode.New(connections, native.Disabled{})
	var releases deployment.Caller
	if path := os.Getenv("RELAY_RELEASE_CONTROL_CONFIG"); path != "" {
		client, err := deployment.LoadClient(path)
		if err != nil {
			fatal(err)
		}
		releases = client
	}
	eng, err := engine.New(ctx, engine.Config{NewTaskEngine: model.EngineDSH, Store: st, Runner: native.Disabled{}, Nodes: runner, Runtime: model.EngineDSH, Connections: connections, ProjectToolsProtected: true, Superagent: cfg.Superagent, SuperagentOwner: cfg.OwnerID, OwnerID: cfg.OwnerID, Deployments: releases})
	if err != nil {
		fatal(err)
	}
	defer eng.Close()
	if n, err := eng.RetireSharedMember(ctx, cfg.MemberID); err != nil {
		fatal(err)
	} else if n > 0 {
		fmt.Fprintf(os.Stderr, "relay: removed the retired shared member identity from %d project(s)\n", n)
	}
	if err := connections.AssignLegacyNodeOwners(eng.CanonicalActor(model.Actor{ID: cfg.OwnerID, Channel: "web", Role: model.RoleOwner}).ID); err != nil {
		fatal(err)
	}
	imManager := &im.Manager{Ctx: ctx, Engine: eng, DSN: dsn, Superagent: cfg.Superagent}
	defer imManager.Close()
	cfg.Connections = connections
	cfg.Nodes = runner
	cfg.OnDingTalk = imManager.Apply
	cfg.SourceReply = imManager.DeliverSuperagent

	addr := os.Getenv("RELAY_ADDR")
	if addr == "" {
		addr = os.Getenv("RELAY_LISTEN")
	}
	if addr == "" {
		addr = "127.0.0.1:7700"
	}
	handler := httpapi.New(eng, cfg)
	// The IM entry reaches personal workspaces through the HTTP server, so it
	// connects only after that exists.
	imManager.Workspaces, imManager.Assistant = eng.PersonalWorkspaces, handler.AssistantRuntime
	if err := imManager.Apply(connections.DingTalk()); err != nil {
		fmt.Fprintln(os.Stderr, "relay: DingTalk disabled:", err)
	}
	defer handler.Close()
	if socket := os.Getenv("RELAY_SUPERAGENT_PLATFORM_SOCKET"); socket != "" {
		closePlatform, err := handler.ServeSuperagentPlatform(socket)
		if err != nil {
			fatal(err)
		}
		defer closePlatform()
	}
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 0, IdleTimeout: 2 * time.Minute}
	// ListenAndServe returns as soon as Shutdown begins, so main waits on
	// drained before the deferred engine and store close: a request still
	// committing must not find the writer connection already gone.
	drained := make(chan struct{})
	failed := false
	go func() {
		defer close(drained)
		select {
		case <-ctx.Done():
		case <-eng.Failed():
			// Memory now holds changes the database never accepted. Exit
			// non-zero so systemd restarts the service and state reloads.
			failed = true
			fmt.Fprintln(os.Stderr, "relay: state persistence failed, restarting:", eng.PersistError())
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		handler.Close()
		_ = srv.Shutdown(shutdownCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatal(err)
	}
	<-drained
	if failed {
		eng.Close()
		st.Close()
		os.Exit(1)
	}
}

func fatal(err error) { fmt.Fprintln(os.Stderr, "relay:", err); os.Exit(1) }
