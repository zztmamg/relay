package engine

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"relay/internal/execnode"
	"relay/internal/native"
)

// WorkspaceRPC runs inside the selected node account. All Git operations and
// verification remain platform operations, outside model-controlled tools.
func WorkspaceRPC(ctx context.Context, c execnode.WorkspaceCall) (execnode.WorkspaceResult, error) {
	var out execnode.WorkspaceResult
	var err error
	switch c.Operation {
	case "initialize_directory":
		out.Path, err = initializeDirectory(ctx, c.Path, c.Key)
	case "inspect_directory":
		out.Path, err = inspectDirectory(ctx, c.Path)
	case "initialize":
		out.Path, out.Branch, out.Commit, err = initializeRepository(ctx, c.Path, c.Key)
	case "inspect":
		out.Path, out.Branch, out.Commit, err = inspectGit(ctx, c.Path)
	case "create_worktree":
		out.Path, out.Branch, out.Commit, err = createWorktree(ctx, c.Project, c.Key)
	case "prepare_worktree":
		out.Path, out.Branch, out.Commit, out.Reused, err = prepareTaskWorktree(ctx, c.Project, c.Task, c.Key)
	case "review_worktree":
		out.Path, err = createReviewWorktree(ctx, c.Project, c.Key, c.Round, c.Candidate)
	case "review_refresh":
		err = refreshReviewWorkspace(ctx, c.Project, c.Path, c.Candidate)
	case "commit":
		err = commitDirtyWorktree(ctx, c.Path, c.Key, c.Step)
	case "changes":
		changes, changeErr := inspectChanges(ctx, c.Task, c.Key)
		out.Changes, err = &changes, changeErr
	case "git":
		out.Output, err = gitOutput(ctx, c.Path, c.Args...)
	case "verify":
		var r native.CommandResult
		r, err = protectedVerification(ctx, c.Path, c.Role, c.Command)
		out.Output, out.ExitCode = r.Output, r.ExitCode
	case "probe":
		out.ProcessState = native.ProbeProcess(c.PID, c.StartedAt)
		if c.Terminate && out.ProcessState == native.ProcessRunning {
			out.Terminated = native.TerminateRecordedProcess(c.PID, c.StartedAt)
		}
	default:
		err = errors.New("unsupported node operation")
	}
	return out, err
}

func workspaceVerify(ctx context.Context, cwd, role, command string) (native.CommandResult, error) {
	if c := execnode.FromContext(ctx); c != nil {
		r, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "verify", Path: cwd, Role: role, Command: command})
		return native.CommandResult{Output: r.Output, ExitCode: r.ExitCode}, err
	}
	return protectedVerification(ctx, cwd, role, command)
}

func (e *Engine) nodeContext(ctx context.Context, id string) (context.Context, error) {
	if id == "" || id == "local" {
		if e.connections != nil {
			ctx = WithVerificationProtection(ctx, e.connections.PrivateDir(), filepath.Join("data", "mvp", "access.env"))
		}
		return ctx, nil
	}
	if e.nodes == nil {
		return nil, errors.New("remote host execution is not configured")
	}
	return e.nodes.Context(ctx, id)
}

func (e *Engine) probeAgentProcess(nodeID string, pid int, started time.Time, terminate bool) (native.ProcessState, bool) {
	if nodeID == "" || nodeID == "local" {
		state := native.ProbeProcess(pid, started)
		return state, terminate && state == native.ProcessRunning && native.TerminateRecordedProcess(pid, started)
	}
	if e.nodes == nil {
		return native.ProcessUnverified, false
	}
	c, err := e.nodes.Client(nodeID)
	if err != nil || c == nil {
		return native.ProcessUnverified, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "probe", PID: pid, StartedAt: started, Terminate: terminate})
	if err != nil {
		return native.ProcessUnverified, false
	}
	return out.ProcessState, out.Terminated
}

type verificationProtectionKey struct{}

// Host-owned policy, never accepted from WorkspaceCall or model arguments.
func WithVerificationProtection(ctx context.Context, roots ...string) context.Context {
	return context.WithValue(ctx, verificationProtectionKey{}, append([]string(nil), roots...))
}
func protectedVerification(ctx context.Context, cwd, role, command string) (native.CommandResult, error) {
	roots, _ := ctx.Value(verificationProtectionKey{}).([]string)
	sandbox, err := native.NewCommandSandboxWithPolicy(cwd, role, native.CommandSandboxPolicy{ProtectedRoots: roots})
	if err != nil {
		return native.CommandResult{}, err
	}
	defer sandbox.Close()
	return sandbox.Run(ctx, command)
}
