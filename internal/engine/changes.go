package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"relay/internal/execnode"
	"relay/internal/model"
)

// Worktree inspection runs on the execution node, including untracked files.
// A candidate is always compared by its immutable commit, never by HEAD.
func inspectChanges(ctx context.Context, t model.Task, scope string) (model.ChangeSet, error) {
	out := model.ChangeSet{Directory: t.WorkDir, NodeID: nodeName(t.NodeID), TaskID: t.ID, Epoch: t.Epoch, Scope: scope, BaseCommit: t.BaseCommit, CandidateCommit: t.CandidateCommit, Files: []model.ChangeFile{}}
	if t.WorkDir == "" || t.BaseCommit == "" {
		return out, nil
	}
	if scope != "working" && scope != "candidate" {
		return out, bad(errors.New("scope must be working or candidate"))
	}
	if scope == "candidate" && t.CandidateCommit == "" {
		return out, fmt.Errorf("%w: no candidate exists", ErrConflict)
	}
	if c := execnode.FromContext(ctx); c != nil {
		r, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "changes", Task: t, Key: scope})
		if err != nil {
			return out, err
		}
		if r.Changes == nil {
			return out, fmt.Errorf("%w: node must be updated for changes inspection", ErrUnavailable)
		}
		return *r.Changes, nil
	}
	args := []string{"--no-pager", "--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--find-renames"}
	refs := []string{t.BaseCommit}
	if scope == "candidate" {
		refs = append(refs, t.CandidateCommit)
	}
	names, err := gitOutput(ctx, t.WorkDir, append(append(append([]string{}, args...), "--name-status", "-z"), refs...)...)
	if err != nil {
		return out, err
	}
	fields := strings.Split(strings.TrimSuffix(names, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); {
		f := model.ChangeFile{Status: fields[i], Path: fields[i+1]}
		i += 2
		if strings.HasPrefix(f.Status, "R") || strings.HasPrefix(f.Status, "C") {
			if i >= len(fields) {
				return out, errors.New("incomplete Git rename metadata")
			}
			f.PreviousPath = f.Path
			f.Path = fields[i]
			i++
		}
		out.Files = append(out.Files, f)
	}

	if scope == "working" {
		untracked, err := gitOutput(ctx, t.WorkDir, "ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return out, err
		}
		for _, path := range strings.Split(untracked, "\x00") {
			if path != "" {
				out.Files = append(out.Files, model.ChangeFile{Path: path, Status: "?"})
			}
		}
	}
	total := 0
	for i := range out.Files {
		f := &out.Files[i]
		var diffArgs []string
		if f.Status == "?" {
			st, statErr := os.Lstat(filepath.Join(t.WorkDir, f.Path))
			if statErr != nil {
				f.Error = statErr.Error()
				continue
			}
			if st.IsDir() {
				f.Truncated = true
				out.Truncated = true
				continue
			}
			diffArgs = []string{"--no-pager", "diff", "--no-ext-diff", "--no-textconv", "--no-index", "--", "/dev/null", f.Path}
		} else {
			diffArgs = append(append(append([]string{}, args...), refs...), "--", f.Path)
			if f.PreviousPath != "" {
				diffArgs = append(diffArgs, f.PreviousPath)
			}
		}
		f.Diff, f.Truncated, err = boundedDiffOutput(ctx, t.WorkDir, f.Status == "?", diffArgs...)
		if err != nil {
			f.Error = err.Error()
			continue
		}

		f.Binary = strings.Contains(f.Diff, "Binary files ") || strings.Contains(f.Diff, "GIT binary patch")
		if f.Truncated || total+len(f.Diff) > 1024*1024 {
			f.Diff = ""
			f.Truncated = true
			out.Truncated = true
		} else {
			total += len(f.Diff)
		}
	}
	// Bind comments to the scope, task generation, paths and displayed content.
	b, _ := json.Marshal(out)
	sum := sha256.Sum256(b)
	out.Version = hex.EncodeToString(sum[:])
	out.ObservedAt = now()
	return out, nil
}

func (e *Engine) TaskChanges(ctx context.Context, actor model.Actor, taskID, scope string) (model.ChangeSet, error) {
	e.mu.RLock()
	t := e.task(taskID)
	if t == nil || e.projectLocked(t.ProjectID).ID == "" {
		e.mu.RUnlock()
		return model.ChangeSet{}, ErrNotFound
	}
	task := *t
	e.mu.RUnlock()
	if scope == "" {
		scope = "working"
	}
	ctx, err := e.nodeContext(ctx, task.NodeID)
	if err != nil {
		return model.ChangeSet{}, err
	}
	out, err := inspectChanges(ctx, task, scope)
	if err != nil {
		return out, err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	current := e.task(taskID)
	if current == nil || current.Epoch != task.Epoch || current.WorkDir != task.WorkDir || current.CandidateCommit != task.CandidateCommit {
		return out, fmt.Errorf("%w: task changed while inspecting changes; refresh", ErrConflict)
	}
	for _, comment := range e.data.ChangeComments {
		if comment.TaskID == taskID && comment.Engine == "" {
			out.Comments = append(out.Comments, comment)
		}
	}
	return out, nil
}

func (e *Engine) changeComment(ctx context.Context, actor model.Actor, raw any) (any, error) {
	var in model.ChangeComment
	if err := decode(raw, &in); err != nil {
		return nil, bad(err)
	}
	if strings.TrimSpace(in.Text) == "" || len(in.Text) > 10000 || in.Line < 1 || (in.Side != "additions" && in.Side != "deletions") {
		return nil, bad(errors.New("valid line, side and comment are required"))
	}
	changes, err := e.TaskChanges(ctx, actor, in.TaskID, in.Scope)
	if err != nil {
		return nil, err
	}
	if in.Version == "" || changes.Version != in.Version {
		return nil, fmt.Errorf("%w: changes have moved; refresh before commenting", ErrConflict)
	}
	valid := false
	for _, f := range changes.Files {
		if f.Path == in.Path && !f.Binary && !f.Truncated && f.Error == "" {
			valid = diffContainsLine(f.Diff, in.Side, in.Line)
		}
	}
	if !valid {
		return nil, bad(errors.New("line is not present in this diff"))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.persistErr != nil {
		return nil, ErrUnavailable
	}
	t := e.task(in.TaskID)
	if t == nil || t.Epoch != changes.Epoch || t.CandidateCommit != changes.CandidateCommit {
		return nil, ErrConflict
	}
	actor = e.canonicalActorLocked(actor)
	in.Engine, in.ProjectID, in.Directory = "", t.ProjectID, changes.Directory
	in.ID = newID("comment")
	in.Actor = actor
	in.CreatedAt = now()
	in.Epoch = changes.Epoch
	e.data.ChangeComments = append(e.data.ChangeComments, in)
	err = e.commitLocked(ctx, in.TaskID, "", "change_commented", "Comment attached to a versioned diff", map[string]any{"comment_id": in.ID, "version": in.Version, "path": in.Path, "line": in.Line})
	return map[string]any{"ok": true, "id": in.ID}, err
}

func diffContainsLine(diff, side string, line int) bool {
	old, newLine := 0, 0
	hunk := false
	for _, s := range strings.Split(diff, "\n") {
		if strings.HasPrefix(s, "@@ ") {
			parts := strings.Fields(s)
			if len(parts) >= 3 {
				old, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(parts[1], "-"), ",")[0])
				newLine, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(parts[2], "+"), ",")[0])
				hunk = true
			}
			continue
		}
		if !hunk || len(s) == 0 {
			continue
		}
		switch s[0] {
		case ' ':
			if (side == "deletions" && old == line) || (side == "additions" && newLine == line) {
				return true
			}
			old++
			newLine++
		case '-':
			if side == "deletions" && old == line {
				return true
			}
			old++
		case '+':
			if side == "additions" && newLine == line {
				return true
			}
			newLine++
		}
	}
	return false
}

// Drain Git output without allocating an unbounded patch in the control plane.
type diffBuffer struct {
	data      []byte
	limit     int
	truncated bool
}

func (b *diffBuffer) Write(p []byte) (int, error) {
	n := len(p)
	keep := b.limit - len(b.data)
	if keep < len(p) {
		p = p[:keep]
		b.truncated = true
	}
	b.data = append(b.data, p...)
	return n, nil
}
func boundedDiffOutput(ctx context.Context, root string, noIndex bool, args ...string) (string, bool, error) {
	cmd := relayGitCommand(ctx, root, args...)
	out := &diffBuffer{limit: 256 * 1024}
	stderr := &diffBuffer{limit: 4096}
	cmd.Stdout = out
	cmd.Stderr = stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !(noIndex && errors.As(err, &exit) && exit.ExitCode() == 1) {
		return "", false, fmt.Errorf("inspect Git diff: %w", err)
	}
	return string(out.data), out.truncated, nil
}
