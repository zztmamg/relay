package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/native"
)

type runtimeSelection struct {
	Role, Runtime, Model string
}

type environmentProofKey struct{}
type environmentProof struct {
	ProjectOnly bool
	NodeID      string
	Node        localconfig.Node
	Selections  []runtimeSelection
}

func (e *Engine) environmentNode(nodeID string) localconfig.Node {
	if e.connections != nil && nodeName(nodeID) != "local" {
		for _, n := range e.connections.Nodes() {
			if n.ID == nodeID {
				return n
			}
		}
	}
	return localconfig.Node{}
}

// Probe before taking the state mutation lock. A command must still match
// this private, request-scoped proof after it takes the lock.
func (e *Engine) prepareCommandEnvironment(ctx context.Context, cmd model.Command) (context.Context, error) {
	switch cmd.Type {
	case "project.create", "project.initialize", "session.create":
	default:
		return ctx, nil
	}
	var in struct {
		ID                string `json:"id"`
		NodeID            string `json:"node_id"`
		ProjectID         string `json:"project_id"`
		RequestID         string `json:"request_id"`
		Runtime           string `json:"runtime"`
		Model             string `json:"model"`
		SupervisorRuntime string `json:"supervisor_runtime"`
		WorkerRuntime     string `json:"worker_runtime"`
		ReviewerRuntime   string `json:"reviewer_runtime"`
		WorkspaceOnly     bool   `json:"workspace_only"`
	}
	// This is a projection shared by multiple commands, not their full schema.
	// Each handler still validates all fields with the strict command decoder.
	data, err := json.Marshal(cmd.Payload)
	if err != nil {
		return ctx, bad(err)
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return ctx, bad(err)
	}
	e.mu.RLock()
	settings := e.settings
	nodeID := in.NodeID
	if cmd.Type == "project.initialize" {
		for _, j := range e.data.ProjectInitializations {
			if j.ID == in.RequestID && (j.ProjectID != "" || j.Status == "deleted") {
				e.mu.RUnlock()
				return ctx, nil // The handler returns the prior result or deletion error.
			}
		}
		if nodeID == "" {
			nodeID = settings.DefaultNode
		}
	}
	if cmd.Type == "session.create" {
		p := e.projectLocked(in.ProjectID)
		if p.ID == "" {
			e.mu.RUnlock()
			return ctx, ErrNotFound
		}
		nodeID = p.NodeID
	}
	projectOnly := cmd.Type != "session.create" && (e.superagent != nil || e.data.Orchestration.NewTasks == model.EngineDSH || in.WorkspaceOnly)
	e.mu.RUnlock()
	if projectOnly {
		// The actual directory/Git RPC below checks the target environment.
		// DSH models and host-side providers are checked when binding its project;
		// registration must not require a legacy native runtime on the node.
		if _, err := e.nodeContext(ctx, nodeID); err != nil {
			return ctx, err
		}
		return context.WithValue(ctx, environmentProofKey{}, environmentProof{ProjectOnly: true, NodeID: nodeName(nodeID), Node: e.environmentNode(nodeID)}), nil
	}
	selections := taskSelections(model.Task{SupervisorRuntime: in.SupervisorRuntime, WorkerRuntime: in.WorkerRuntime, ReviewerRuntime: in.ReviewerRuntime}, settings)
	if cmd.Type == "session.create" {
		if in.Model == "" {
			in.Model = settings.WorkerModel
		}
		selections = []runtimeSelection{{"会话", firstRuntime(in.Runtime, settings.WorkerRuntime), in.Model}}
	}
	proof := environmentProof{NodeID: nodeName(nodeID), Node: e.environmentNode(nodeID), Selections: selections}
	if err := e.checkExecutionEnvironment(ctx, nodeID, selections...); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, environmentProofKey{}, proof), nil
}

func (e *Engine) requireCommandEnvironment(ctx context.Context, nodeID string, selections ...runtimeSelection) error {
	p, ok := ctx.Value(environmentProofKey{}).(environmentProof)
	if !ok || p.NodeID != nodeName(nodeID) || p.Node != e.environmentNode(nodeID) || !p.ProjectOnly && !slices.Equal(p.Selections, selections) {
		return fmt.Errorf("%w: 执行配置已变化或尚未检查，请重新提交以检查目标节点", ErrConflict)
	}
	if p.ProjectOnly {
		return ctx.Err()
	}
	for _, selection := range selections {
		if err := e.validateModelSelection(selection.Runtime, selection.Model); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func nodeName(id string) string {
	if id == "" {
		return "local"
	}
	return id
}

func (e *Engine) validateModelSelection(runtime, selectedModel string) error {
	if runtime != "pi" && runtime != "codex" {
		return bad(fmt.Errorf("unsupported runtime: %s", runtime))
	}
	if e.connections == nil {
		return nil
	}
	config, err := e.connections.ModelConfig(selectedModel)
	if err != nil {
		return bad(err)
	}
	if runtime == "codex" {
		if _, err := native.ProviderFromPiConfig(selectedModel, config); err != nil {
			return bad(err)
		}
	}
	return nil
}

// Check the execution node, not the control-plane host. This only probes
// installed capabilities and configured models; it never invokes a model,
// installs a runtime, or silently selects a different runtime or node.
func (e *Engine) checkExecutionEnvironment(ctx context.Context, nodeID string, selections ...runtimeSelection) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, selection := range selections {
		if err := e.validateModelSelection(selection.Runtime, selection.Model); err != nil {
			return fmt.Errorf("节点 %s 的 %s 配置不可用：%w", nodeName(nodeID), selection.Role, err)
		}
	}
	if p, ok := ctx.Value(environmentProofKey{}).(environmentProof); ok && p.NodeID == nodeName(nodeID) && p.Node == e.environmentNode(nodeID) {
		matched := true
		for _, selection := range selections {
			matched = matched && slices.ContainsFunc(p.Selections, func(s runtimeSelection) bool {
				return s.Runtime == selection.Runtime && s.Model == selection.Model
			})
		}
		if matched {
			return nil
		}
	}
	var reports map[string]native.CapabilityReport
	if nodeName(nodeID) != "local" {
		if e.nodes == nil {
			return fmt.Errorf("%w: 节点 %s 未配置执行连接", ErrUnavailable, nodeID)
		}
		client, err := e.nodes.Client(nodeID)
		if err != nil || client == nil {
			return fmt.Errorf("%w: 节点 %s 未配置执行连接", ErrUnavailable, nodeID)
		}
		info := client.Inspect(ctx)
		if info.Status != "online" {
			return fmt.Errorf("%w: 节点 %s 环境检查失败，无法连接执行账号", ErrUnavailable, nodeID)
		}
		if !info.Git || !info.Sandbox {
			return fmt.Errorf("%w: 节点 %s 环境未就绪（Git=%t，执行隔离=%t）", ErrUnavailable, nodeID, info.Git, info.Sandbox)
		}
		reports = info.Runtimes
		if len(reports) == 0 {
			return fmt.Errorf("%w: 节点 %s 未返回运行时能力，请更新 relay-node", ErrUnavailable, nodeID)
		}
	} else {
		if e.runner == nil {
			return ErrUnavailable
		}
		reports = e.RuntimeCapabilities()
		// Legacy embedded runners have only Health; production uses the
		// multiplexer and its per-runtime capability reports.
		if len(reports) == 0 {
			if !e.runner.Health().Available {
				return fmt.Errorf("%w: 本机执行环境不可用", ErrUnavailable)
			}
			return nil
		}
		if _, err := exec.LookPath("git"); err != nil {
			return fmt.Errorf("%w: 本机缺少 Git", ErrUnavailable)
		}
		if runtime.GOOS == "linux" {
			if _, err := exec.LookPath("bwrap"); err != nil {
				return fmt.Errorf("%w: 本机缺少执行隔离工具 bwrap", ErrUnavailable)
			}
		}
	}
	for _, selection := range selections {
		report, ok := reports[selection.Runtime]
		if !ok || !report.Available || !report.Runnable {
			reason := strings.TrimSpace(report.Error)
			if reason == "" {
				reason = strings.TrimSpace(report.UnavailableReason)
			}
			if reason == "" {
				reason = "运行时未安装、未接入或不可执行"
			}
			return fmt.Errorf("%w: 节点 %s 的 %s 无法使用 %s：%s；未启动 Agent，请先修复该节点环境", ErrUnavailable, nodeName(nodeID), selection.Role, selection.Runtime, reason)
		}
	}
	return ctx.Err()
}

func taskSelections(t model.Task, settings model.Settings) []runtimeSelection {
	return []runtimeSelection{
		{"PS", firstRuntime(t.SupervisorRuntime, settings.SupervisorRuntime), settings.ManagerModel},
		{"Worker", firstRuntime(t.WorkerRuntime, settings.WorkerRuntime), settings.WorkerModel},
		{"Reviewer", firstRuntime(t.ReviewerRuntime, settings.ReviewerRuntime), settings.ReviewerModel},
	}
}
