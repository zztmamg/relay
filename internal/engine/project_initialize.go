package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"relay/internal/execnode"
)

// Initialization owns only a newly allocated child directory. A marker lets a
// recorded attempt resume without ever treating an existing repository as ours.
func initializeRepository(ctx context.Context, path, key string) (string, string, string, error) {
	if !filepath.IsAbs(path) || key == "" || filepath.Base(path) != key {
		return "", "", "", ErrBadRequest
	}
	if c := execnode.FromContext(ctx); c != nil {
		v, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "initialize", Path: path, Key: key})
		return v.Path, v.Branch, v.Commit, err
	}
	path, err := prepareInitializedDirectory(path, key)
	if err != nil {
		return "", "", "", err
	}
	if _, err = gitOutput(ctx, path, "init"); err != nil {
		return "", "", "", err
	}
	// Keep the ownership marker outside the tracked tree without overwriting user files.
	exclude := filepath.Join(path, ".git", "info", "exclude")
	f, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		return "", "", "", err
	}
	_, err = f.WriteString("\n.relay-initializing\n")
	closeErr := f.Close()
	if err != nil {
		return "", "", "", err
	}
	if closeErr != nil {
		return "", "", "", closeErr
	}
	if _, err = gitOutput(ctx, path, "rev-parse", "--verify", "HEAD"); err != nil {
		if _, err = gitOutput(ctx, path, "symbolic-ref", "HEAD", "refs/heads/main"); err != nil {
			return "", "", "", err
		}
		if _, err = gitOutput(ctx, path, "-c", "user.name=Relay", "-c", "user.email=relay@localhost", "commit", "--allow-empty", "-m", "Initialize project"); err != nil {
			return "", "", "", err
		}
	}
	return inspectGit(ctx, path)
}

func initializeDirectory(ctx context.Context, path, key string) (string, error) {
	if !filepath.IsAbs(path) || key == "" || filepath.Base(path) != key {
		return "", ErrBadRequest
	}
	if c := execnode.FromContext(ctx); c != nil {
		v, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "initialize_directory", Path: path, Key: key})
		return v.Path, err
	}
	return prepareInitializedDirectory(path, key)
}

func inspectDirectory(ctx context.Context, path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", ErrBadRequest
	}
	if c := execnode.FromContext(ctx); c != nil {
		v, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "inspect_directory", Path: path})
		return v.Path, err
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: 项目路径必须是目录", ErrBadRequest)
	}
	return root, nil
}

// Both kinds of new project use the existing ownership marker. Retrying never
// adopts an arbitrary pre-existing directory or a link to another directory.
func prepareInitializedDirectory(path, key string) (string, error) {
	root, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	path = filepath.Join(root, key)
	marker := filepath.Join(path, ".relay-initializing")
	if err = os.Mkdir(path, 0755); err != nil {
		if !os.IsExist(err) {
			return "", err
		}
		info, statErr := os.Lstat(path)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
			return "", ErrConflict
		}
		data, readErr := os.ReadFile(marker)
		if readErr != nil || string(data) != key {
			return "", fmt.Errorf("%w: existing directory is not owned by this initialization", ErrConflict)
		}
	} else if err = os.WriteFile(marker, []byte(key), 0600); err != nil {
		return "", err
	}
	return path, nil
}
