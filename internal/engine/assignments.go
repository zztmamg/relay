package engine

import (
	"context"
	"errors"
	"strings"

	"relay/internal/execnode"
	"relay/internal/model"
)

func cloneSubtasks(in []model.Subtask) []model.Subtask {
	out := make([]model.Subtask, len(in))
	for i, s := range in {
		out[i] = s
		out[i].DependsOn = append([]string(nil), s.DependsOn...)
		out[i].WriteScopes = append([]string(nil), s.WriteScopes...)
		out[i].Acceptance = append([]string(nil), s.Acceptance...)
		out[i].Verification = append([]string(nil), s.Verification...)
		if s.Review != nil {
			r := *s.Review
			r.Findings = append([]string(nil), s.Review.Findings...)
			out[i].Review = &r
		}
	}
	return out
}

func refreshReviewWorkspace(ctx context.Context, p model.Project, dir, candidate string) error {
	if c := execnode.FromContext(ctx); c != nil {
		_, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "review_refresh", Project: p, Path: dir, Candidate: candidate})
		return err
	}
	current, err := gitOutput(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	status, err := gitOutput(ctx, dir, "status", "--porcelain")
	if err != nil || strings.TrimSpace(status) != "" {
		return errors.New("review workspace has local changes; reconcile before refresh")
	}
	branch, branchErr := gitOutput(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD")
	if branchErr == nil || strings.TrimSpace(branch) != "" || !registeredWorktree(ctx, p.Path, dir, "", strings.TrimSpace(current)) {
		return errors.New("review workspace is not a registered detached checkout")
	}
	return runGit(ctx, dir, "checkout", "--detach", candidate)
}
