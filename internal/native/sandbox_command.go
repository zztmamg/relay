package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CommandSandbox describes the only shell tool exposed to managed Pi. It
// contains no model credentials. The Pi extension can spawn Binary with Args
// plus the requested command, using Env; Go verification uses Run directly.
type CommandSandbox struct {
	Binary         string            `json:"binary"`
	Args           []string          `json:"args"`
	Env            map[string]string `json:"env"`
	Cwd            string            `json:"cwd"`
	ProtectedRoots []string          `json:"protected_roots,omitempty"`
	Search         *PiSearchRuntime  `json:"search,omitempty"`
	root           string
}

type CommandResult struct {
	Output   string `json:"output"`
	ExitCode int    `json:"exit_code"`
}

func NewCommandSandboxWithPolicy(cwd, role string, policy CommandSandboxPolicy) (*CommandSandbox, error) {
	cwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, fmt.Errorf("resolve tool workspace: %w", err)
	}
	if !filepath.IsAbs(cwd) {
		return nil, errors.New("tool workspace must be absolute")
	}
	protectedRoots, err := canonicalProtectedRoots(policy.ProtectedRoots)
	if err != nil {
		return nil, err
	}
	if protectedPath(cwd, protectedRoots) {
		return nil, errors.New("workspace is inside a protected private directory")
	}
	policy.ProtectedRoots = protectedRoots
	if runtime.GOOS == "linux" {
		return newLinuxCommandSandbox(cwd, role, policy)
	}
	binary := os.Getenv("RELAY_CODEX_BIN")
	if binary == "" {
		binary = "codex"
	}
	binary, err = exec.LookPath(binary)
	if err != nil {
		return nil, errors.New("codex sandbox executable is required for isolated tools")
	}
	root, err := os.MkdirTemp("", "relay-command-")
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	s := &CommandSandbox{Binary: binary, Cwd: cwd, root: root}
	fail := func(err error) (*CommandSandbox, error) { s.Close(); return nil, err }
	scratch := filepath.Join(root, "scratch")
	if err := os.Mkdir(scratch, 0700); err != nil {
		return fail(err)
	}
	access := "read"
	if role == "worker" && len(policy.WriteRoots) == 0 {
		access = "write"
	}
	var config strings.Builder
	config.WriteString("default_permissions = \"relay\"\n[permissions.relay.filesystem]\n\":minimal\" = \"read\"\n")
	fmt.Fprintf(&config, "%s = %s\n%s = \"write\"\n", strconv.Quote(cwd), strconv.Quote(access), strconv.Quote(scratch))
	for _, path := range policy.WriteRoots {
		fmt.Fprintf(&config, "%s = \"write\"\n", strconv.Quote(path))
	}
	// A linked worktree's .git is a pointer file. Workers must not redirect
	// subsequent platform Git operations to a different repository.
	fmt.Fprintf(&config, "%s = \"deny\"\n", strconv.Quote(filepath.Join(cwd, ".git")))
	paths := []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}
	// Toolchain roots are read-only executable installations, never the user's
	// home or agent configuration. Resolve Python's actual installation because
	// /usr/bin/python3 on macOS dispatches through inaccessible Xcode locations.
	roots := strings.Split(os.Getenv("RELAY_TOOLCHAIN_ROOTS"), string(os.PathListSeparator))
	probeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	probe := exec.CommandContext(probeCtx, "python3", "-I", "-c", "import sys;print(sys.base_prefix)")
	probe.Dir = root
	if out, err := probe.Output(); err == nil {
		roots = append(roots, strings.TrimSpace(string(out)))
	}
	cancel()
	seen := map[string]bool{}
	for _, candidate := range roots {
		if candidate == "" {
			continue
		}
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil || !filepath.IsAbs(resolved) || resolved == "/" {
			continue
		}
		home, _ := os.UserHomeDir()
		if resolved == home || resolved == filepath.Dir(home) {
			return fail(errors.New("toolchain root must not expose a home directory"))
		}
		if seen[resolved] {
			continue
		}
		seen[resolved] = true
		fmt.Fprintf(&config, "%s = \"read\"\n", strconv.Quote(resolved))
		paths = append([]string{filepath.Join(resolved, "bin")}, paths...)
	}
	for _, path := range policy.ReadRoots {
		if path, err := safeReadPath(path); err == nil && !protectedPath(path, protectedRoots) && path != cwd && !strings.HasPrefix(path, cwd+string(os.PathSeparator)) {
			fmt.Fprintf(&config, "%s = \"read\"\n", strconv.Quote(path))
		}
	}
	for _, path := range protectedRoots {
		if path != filepath.Join(cwd, ".git") {
			fmt.Fprintf(&config, "%s = \"deny\"\n", strconv.Quote(path))
		}
	}
	config.WriteString("[permissions.relay.network]\nenabled = false\n")
	if err := os.WriteFile(filepath.Join(root, "config.toml"), []byte(config.String()), 0600); err != nil {
		return fail(err)
	}
	// Parent environment permits finding the sandbox launcher, while env -i
	// removes everything before running model-authored shell commands.
	s.Env = map[string]string{"PATH": os.Getenv("PATH"), "HOME": root, "CODEX_HOME": root, "TMPDIR": scratch}
	s.Args = []string{"sandbox", "--permission-profile", "relay", "-C", cwd, "/usr/bin/env", "-i", "PATH=" + strings.Join(paths, string(os.PathListSeparator)), "HOME=" + scratch, "TMPDIR=" + scratch, "LANG=en_US.UTF-8", "/bin/bash", "--noprofile", "--norc", "-c"}
	return s, nil
}

func (s *CommandSandbox) Close() {
	if s != nil && s.root != "" {
		_ = os.RemoveAll(s.root)
	}
}

func (s *CommandSandbox) Run(ctx context.Context, command string) (CommandResult, error) {
	args := append(append([]string{}, s.Args...), command)
	cmd := exec.CommandContext(ctx, s.Binary, args...)
	cmd.Dir = s.Cwd
	for key, value := range s.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { terminateProcessGroup(cmd); return nil }
	cmd.WaitDelay = 3 * time.Second
	out := &boundedCommandOutput{}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	// Reap any managed descendants left behind by a shell that exited early.
	terminateProcessGroup(cmd)
	result := CommandResult{Output: out.String(), ExitCode: 0}
	if err != nil {
		result.ExitCode = -1
		if exit, ok := err.(*exec.ExitError); ok {
			result.ExitCode = exit.ExitCode()
		}
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if _, ok := err.(*exec.ExitError); !ok {
			return result, err
		}
	}
	return result, nil
}

type boundedCommandOutput struct {
	mu        sync.Mutex
	data      []byte
	truncated bool
}

func (b *boundedCommandOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	remaining := (1 << 20) - len(b.data)
	if len(p) > remaining {
		p = p[:remaining]
		b.truncated = true
	}
	b.data = append(b.data, p...)
	return n, nil
}
func (b *boundedCommandOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := string(b.data)
	if b.truncated {
		s += "\n[tool output truncated at 1 MiB]"
	}
	return s
}

func safeReadPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	if real == "/" || real == home || real == filepath.Dir(home) || real != abs {
		return "", errors.New("unsafe resource root")
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !st.IsDir() && !st.Mode().IsRegular() {
		return "", errors.New("read path must be a regular file or directory")
	}
	return real, nil
}
