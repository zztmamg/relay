package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"relay/internal/execnode"
	"relay/internal/model"
	"relay/internal/wikifs"
)

// The project Wiki is a git directory of Markdown files on a node. The engine
// only knows where it is and who may open it; pages, history and search are
// read from the directory each time.

func (e *Engine) wikiConfigLocked(project string) *model.WikiConfig {
	for i := range e.data.WikiConfigs {
		if e.data.WikiConfigs[i].ProjectID == project {
			return &e.data.WikiConfigs[i]
		}
	}
	// A project set up before the Wiki became a plain git directory keeps its
	// location: the Markdown directory was always the authority.
	for _, old := range e.data.KnowledgeConfigs {
		if old.ProjectID == project && old.Root != "" {
			e.data.WikiConfigs = append(e.data.WikiConfigs, model.WikiConfig{ProjectID: project, Enabled: old.Enabled, NodeID: old.NodeID, Root: old.Root, UpdatedAt: now()})
			return &e.data.WikiConfigs[len(e.data.WikiConfigs)-1]
		}
	}
	return nil
}

// WikiStatus is what project members see about the Wiki's location.
type WikiStatus struct {
	Enabled   bool   `json:"enabled"`
	NodeID    string `json:"nodeId,omitempty"`
	Directory string `json:"directory,omitempty"`
	CanManage bool   `json:"canManage"`
}

func (e *Engine) WikiStatus(actor model.Actor, project string) (WikiStatus, error) {
	e.mu.Lock() // may record the migrated location
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if !e.canAccessProjectLocked(actor, project) {
		return WikiStatus{}, ErrNotFound
	}
	status := WikiStatus{CanManage: e.projectAdminLocked(actor, e.projectLocked(project))}
	if cfg := e.wikiConfigLocked(project); cfg != nil {
		status.Enabled, status.NodeID, status.Directory = cfg.Enabled, cfg.NodeID, cfg.Root
	}
	return status, nil
}

func (e *Engine) wikiNode(ctx context.Context, cfg model.WikiConfig, call wikifs.Call) (wikifs.Result, error) {
	call.Root = cfg.Root
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if cfg.NodeID == "" || cfg.NodeID == "local" {
		return wikifs.Execute(ctx, call)
	}
	if e.nodes == nil {
		return wikifs.Result{}, ErrUnavailable
	}
	node, err := e.nodes.Client(cfg.NodeID)
	if err != nil || node == nil {
		return wikifs.Result{}, fmt.Errorf("%w: Wiki 所在的节点暂时连接不上", ErrUnavailable)
	}
	return node.Wiki(ctx, call)
}

// ConfigureWiki turns the Wiki on or off and sets where it lives. Turning it
// on prepares the directory as a git repository; turning it off leaves every
// file in place.
func (e *Engine) ConfigureWiki(ctx context.Context, actor model.Actor, project string, enabled bool, nodeID, root string) (WikiStatus, error) {
	if nodeID == "" {
		nodeID = "local"
	}
	root = filepath.Clean(root)
	e.mu.RLock()
	actor = e.canonicalActorLocked(actor)
	p := e.projectLocked(project)
	allowed := p.ID != "" && e.canAccessProjectLocked(actor, project) && e.projectAdminLocked(actor, p)
	if allowed && enabled && e.nodeNeedsApprovalLocked(project, nodeID) {
		e.mu.RUnlock()
		return WikiStatus{}, fmt.Errorf("%w: Wiki 需要持续可读的项目节点，不能放在临时申请节点", ErrConflict)
	}
	// The Wiki lives on a node the project already works on. Otherwise a
	// project administrator could have Relay create and read files on a node
	// that was never shared with the project.
	projectNode := p.NodeID == nodeID || p.NodeID == "" && nodeID == "local"
	for _, resource := range p.Resources {
		projectNode = projectNode || resource.NodeID == nodeID
	}
	e.mu.RUnlock()
	if !allowed {
		return WikiStatus{}, ErrForbidden
	}
	if enabled && !projectNode {
		return WikiStatus{}, fmt.Errorf("%w: Wiki 只能放在这个项目已经使用的节点上", ErrForbidden)
	}
	// The control host is an execution node for its owner only.
	if enabled && nodeID == "local" && !actor.IsOwner() {
		return WikiStatus{}, fmt.Errorf("%w: 控制主机只对所有者开放；请把 Wiki 放在项目的其他节点上", ErrForbidden)
	}
	if enabled {
		if !filepath.IsAbs(root) || root == "/" {
			return WikiStatus{}, fmt.Errorf("%w: 请填写 Wiki 目录在节点上的绝对路径", ErrBadRequest)
		}
		// Done before saving: an unreachable node or unwritable directory must
		// not leave the project pointing at a Wiki that does not exist.
		if _, err := e.wikiNode(ctx, model.WikiConfig{NodeID: nodeID, Root: root}, wikifs.Call{Operation: "init"}); err != nil {
			if errors.Is(err, execnode.ErrNodeUnavailable) || errors.Is(err, ErrUnavailable) {
				return WikiStatus{}, fmt.Errorf("%w: 这个节点暂时连接不上，Wiki 设置没有保存", ErrUnavailable)
			}
			return WikiStatus{}, fmt.Errorf("%w: 无法在节点上准备 Wiki 目录：%v", ErrConflict, err)
		}
	}
	imported := false
	if enabled {
		// Messages people saved under the previous implementation were kept
		// only in Relay's state. Put them where the Wiki now lives.
		e.mu.Lock()
		prior := e.wikiConfigLocked(project)
		done := prior != nil && prior.LegacyNotesImported
		raw := append(json.RawMessage(nil), e.data.LegacyKnowledgeSources...)
		e.mu.Unlock()
		if !done {
			var sources []struct {
				ID        string    `json:"id"`
				ProjectID string    `json:"project_id"`
				Kind      string    `json:"kind"`
				Text      string    `json:"text"`
				CreatedAt time.Time `json:"created_at"`
			}
			_ = json.Unmarshal(raw, &sources)
			for _, source := range sources {
				if source.ProjectID != project || source.Kind != "explicit_archive" || strings.TrimSpace(source.Text) == "" {
					continue
				}
				body := fmt.Sprintf("---\nsaved_at: %s\nsource: 此前手动保存到 Wiki 的消息\n---\n\n%s\n", source.CreatedAt.UTC().Format(time.RFC3339), strings.TrimSpace(source.Text))
				if _, err := e.wikiNode(ctx, model.WikiConfig{NodeID: nodeID, Root: root}, wikifs.Call{Operation: "note", Path: "saved-" + source.ID, Body: body, Message: "导入此前手动保存的消息", Author: "Relay"}); err != nil {
					return WikiStatus{}, fmt.Errorf("%w: 导入此前保存的消息失败：%v", ErrConflict, err)
				}
			}
			imported = true
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return WikiStatus{}, err
	}
	cfg := e.wikiConfigLocked(project)
	if cfg == nil {
		e.data.WikiConfigs = append(e.data.WikiConfigs, model.WikiConfig{ProjectID: project})
		cfg = &e.data.WikiConfigs[len(e.data.WikiConfigs)-1]
	}
	cfg.Enabled, cfg.UpdatedAt = enabled, now()
	if enabled {
		cfg.NodeID, cfg.Root = nodeID, root
		cfg.LegacyNotesImported = cfg.LegacyNotesImported || imported
	}
	if err := e.productCommitLocked(ctx, actor, project, "wiki_configured", project); err != nil {
		return WikiStatus{}, err
	}
	return WikiStatus{Enabled: cfg.Enabled, NodeID: cfg.NodeID, Directory: cfg.Root, CanManage: true}, nil
}

// Wiki runs one operation on the project's Wiki. Reading is for every project
// member; undoing a change is for the project's owner and administrators.
func (e *Engine) Wiki(ctx context.Context, actor model.Actor, project string, call wikifs.Call) (wikifs.Result, error) {
	e.mu.Lock()
	actor = e.canonicalActorLocked(actor)
	if !e.canAccessProjectLocked(actor, project) {
		e.mu.Unlock()
		return wikifs.Result{}, ErrNotFound
	}
	cfg := e.wikiConfigLocked(project)
	admin := e.projectAdminLocked(actor, e.projectLocked(project))
	var config model.WikiConfig
	if cfg != nil {
		config = *cfg
	}
	e.mu.Unlock()
	if !config.Enabled {
		return wikifs.Result{}, fmt.Errorf("%w: 这个项目没有启用 Wiki", ErrConflict)
	}
	switch call.Operation {
	case "tree", "preview", "read", "search", "history", "show":
	case "note":
		call.Author = actor.Name
		if call.Author == "" {
			call.Author = actor.ID
		}
	case "revert":
		if !admin {
			return wikifs.Result{}, fmt.Errorf("%w: 只有项目所有者和管理员可以撤销 Wiki 的修改", ErrForbidden)
		}
		call.Author = actor.Name
		if call.Author == "" {
			call.Author = actor.ID
		}
	default:
		return wikifs.Result{}, ErrBadRequest
	}
	result, err := e.wikiNode(ctx, config, call)
	return result, wikiError(err)
}

// wikiError keeps the reason a Wiki operation was refused (a bad path, a
// directory that is not prepared, a change that cannot be undone) so the
// person sees it instead of a generic service failure.
func wikiError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, wikifs.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, ErrUnavailable), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, execnode.ErrNodeUnavailable):
		return fmt.Errorf("%w: Wiki 所在的节点暂时连接不上", ErrUnavailable)
	}
	return fmt.Errorf("%w: %v", ErrConflict, err)
}

// WikiForAgents answers the runtime on behalf of a project's agents. Agents
// that run on the Wiki's node also read and edit the directory directly; this
// is for the ones that do not (the project assistant, a personal assistant).
func (e *Engine) WikiForAgents(ctx context.Context, project string, call wikifs.Call) (any, error) {
	e.mu.Lock()
	cfg := e.wikiConfigLocked(project)
	var config model.WikiConfig
	if cfg != nil {
		config = *cfg
	}
	projectNode := e.projectLocked(project).NodeID
	e.mu.Unlock()
	if !config.Enabled {
		return map[string]any{"enabled": false, "message": "此项目未启用 Wiki"}, nil
	}
	if call.Operation == "info" {
		if projectNode == "" {
			projectNode = "local"
		}
		// onProjectNode tells a Worker, which runs on the project's node,
		// whether it can open the directory itself.
		return map[string]any{"enabled": true, "nodeId": config.NodeID, "directory": config.Root, "onProjectNode": config.NodeID == projectNode, "index": "index.md", "guide": wikiGuide}, nil
	}
	if call.Operation != "search" && call.Operation != "read" {
		return nil, ErrBadRequest
	}
	result, err := e.wikiNode(ctx, config, call)
	if err = wikiError(err); err != nil {
		return nil, err
	}
	return result, nil
}

// wikiGuide is how agents keep the Wiki. Adapted from the Hermes "llm-wiki"
// skill and OpenClaw's wiki-maintainer skill: the agent maintains plain
// Markdown with its ordinary tools; there is no separate pipeline.
const wikiGuide = `The project Wiki is a git repository of Markdown files. It holds what stays true across tasks: decisions and their reasons, how things are set up, conventions, known pitfalls. It is not a log of what was done.

Reading
- Start at index.md; it lists every page with one line on what it covers. Follow links from there, or search the directory.
- Prefer the Wiki over guessing. Cite each source as a Markdown link relative to this Wiki root, e.g. [Decision](decisions/example.md). Use plain text for paths outside the Wiki.

Writing (only when your task's approved plan covers the work that produced the knowledge)
- One topic per page. Update the existing page for a topic; create a new one only when no page fits, and add it to index.md.
- Write the fact and, when it is a decision, the reason and date. Link to the source: task, file path with commit, or message.
- Correct what is now wrong instead of appending a contradiction. Remove what no longer applies.
- Files under inbox/ are raw notes people saved. Fold what is durable into the right pages, then delete the note.
- Pages under formal/ are reviewed documents. Change one only when the approved plan names that page.
- Commit only the Markdown pages you intentionally edited. Use git add -- <pages> and git commit --only -m "<what changed and why>" -- <pages>. Leave others' staged or unstaged changes alone. Never rewrite history.
- Do not store secrets, tokens or personal data.`

// SaveNoteToWiki files one message its author chose from their own private
// conversation into the Wiki's inbox. Only an authenticated person can call
// this; agents have no tool for it, so private text never enters the Wiki
// unless its owner asked.
func (e *Engine) SaveNoteToWiki(ctx context.Context, actor model.Actor, project, conversation, session string, seq int, text string, truncated bool) (wikifs.Result, error) {
	e.mu.RLock()
	actor = e.canonicalActorLocked(actor)
	owned := false
	for _, c := range e.data.Conversations {
		if conversation != "" && c.ID == conversation && c.OwnerID == actor.ID && (c.Kind == "chat" || c.Kind == "assistant") && c.SessionID == session {
			owned = true
		}
	}
	e.mu.RUnlock()
	if !owned || seq < 0 {
		return wikifs.Result{}, ErrForbidden
	}
	if strings.TrimSpace(text) == "" || truncated {
		return wikifs.Result{}, fmt.Errorf("%w: 这条消息为空或过长，无法保存到 Wiki", ErrBadRequest)
	}
	name := actor.Name
	if name == "" {
		name = actor.ID
	}
	sum := sha256.Sum256([]byte(session))
	body := fmt.Sprintf("---\nsaved_by: %q\nsaved_at: %s\nsource: 私人会话中由本人选择保存的消息\n---\n\n%s\n", name, now().UTC().Format(time.RFC3339), strings.TrimSpace(text))
	return e.Wiki(ctx, actor, project, wikifs.Call{Operation: "note", Path: fmt.Sprintf("%x-%d", sum[:4], seq), Body: body, Message: name + " 保存了一条笔记"})
}
