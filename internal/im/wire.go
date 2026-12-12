package im

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/superagent"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func AttachConfig(parent context.Context, e *engine.Engine, dsn string, cfg Config, ownerIDs, memberIDs string, runtime ...*superagent.Client) (func(), error) {
	noop := func() {}
	if cfg.ClientID == "" && cfg.ClientSecret == "" {
		return noop, nil
	}
	actors := BindActors(ownerIDs, memberIDs)
	for id, actor := range actors {
		actor.Channel = "dingtalk"
		actor.OriginID = actor.ID
		actor.CorpID = cfg.CorpID
		actor.AccountID = cfg.ClientID
		actors[id] = actor
	}
	// Staff IDs listed in the settings are optional now: people link their
	// own DingTalk identity from a private chat with the bot.
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		e.SetIMStatus(model.IMHealth{Configured: false, Error: "请配置钉钉应用 Client ID 和 Client Secret"})
		return noop, errors.New("DingTalk configuration incomplete")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return noop, errors.New("IM receipt database unavailable")
	}
	resolve := func(corp, sender string) (model.Actor, bool) {
		if corp == "" {
			corp = cfg.CorpID
		}
		return e.LinkedActor("dingtalk", corp, cfg.ClientID, "dingtalk:"+sender)
	}
	mint := func(ctx context.Context, corp, sender string) (string, error) {
		if corp == "" {
			corp = cfg.CorpID
		}
		return e.MintBinding(ctx, model.Actor{Channel: "dingtalk", OriginID: "dingtalk:" + sender, CorpID: corp, AccountID: cfg.ClientID})
	}
	router := &Router{Resolve: resolve, MintBinding: mint, WebURL: cfg.WebURL, Workspaces: cfg.Workspaces, Assistant: cfg.Assistant, Actors: actors, DB: db, CorpID: cfg.CorpID, AccountID: cfg.ClientID, Snapshot: e.State, Execute: func(ctx context.Context, actor model.Actor, cmd model.Command) (map[string]any, error) {
		result, err := e.Execute(ctx, actor, cmd)
		if err != nil {
			return nil, err
		}
		if value, ok := result.(map[string]any); ok {
			return value, nil
		}
		return map[string]any{"ok": true}, nil
	}}
	if len(runtime) > 0 {
		router.Superagent, router.SuperagentApprovals = runtime[0], e
	}
	if err = router.Init(parent); err != nil {
		db.Close()
		return noop, errors.New("IM receipt table initialization failed")
	}
	ctx, cancel := context.WithCancel(parent)
	cfg.SendText = e.NotifyDingTalkRobot
	bridge := New(cfg, router.Handle)
	router.PrepareMedia = bridge.prepareMedia
	bridge.router = router
	router.DeliverNotification = bridge.deliverNotification

	if cfg.OnRouter != nil {
		cfg.OnRouter(router)
	}
	revisions, unsubscribe := e.Subscribe()
	notificationsDone := make(chan struct{})
	go func() {
		defer close(notificationsDone)
		defer unsubscribe()
		router.runNotifications(ctx, revisions, bridge.notify, func(err error) {
			bridge.mu.Lock()
			bridge.status.DeliveryError = err.Error()
			bridge.mu.Unlock()
		})
	}()
	update := func() {
		s := bridge.Status()
		e.SetIMStatus(model.IMHealth{Inbound: s.Inbound, Configured: s.Configured, Connected: s.Connected, Started: s.Started, Error: s.Error, LastMessageAt: s.LastMessageAt, LastReplyAt: s.LastReplyAt, DeliveryError: s.DeliveryError})
	}
	update()
	done := make(chan struct{})
	go func() { defer close(done); _ = bridge.Run(ctx); update() }()
	updatesDone := make(chan struct{})
	go func() {
		defer close(updatesDone)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				update()
			}
		}
	}()
	return func() {
		cancel()
		<-done
		<-updatesDone
		<-notificationsDone
		db.Close()
	}, nil
}

// Durable operation IDs accept only letters, digits, underscores and hyphens.
// receiptKey is a JSON tuple, so use its digest as the transport's stable ID.
// Include the fingerprint so distinct updates don't share a delivery receipt.
func robotNotificationID(n notification) string {
	digest := sha256.Sum256([]byte(receiptKey(n.ID, n.Fingerprint)))
	return "notice-" + hex.EncodeToString(digest[:])
}
