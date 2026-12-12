package native

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Linux nodes use a private mount/PID/network namespace. A failed namespace
// setup is an execution error; it never falls back to an unrestricted shell.
func newLinuxCommandSandbox(cwd, role string, policy CommandSandboxPolicy) (*CommandSandbox, error) {
	binary, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, errors.New("bubblewrap is required for Linux node isolation")
	}
	root, err := os.MkdirTemp("", "relay-command-")
	if err != nil {
		return nil, err
	}
	s := &CommandSandbox{Binary: binary, Cwd: cwd, root: root}
	fail := func(err error) (*CommandSandbox, error) { s.Close(); return nil, err }
	scratch := filepath.Join(root, "scratch")
	if err := os.Mkdir(scratch, 0700); err != nil {
		return fail(err)
	}
	args := []string{"--unshare-all", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"}
	for _, path := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64"} {
		st, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fail(err)
		}
		if st.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return fail(err)
			}
			args = append(args, "--symlink", target, path)
		} else {
			args = append(args, "--ro-bind", path, path)
		}
	}
	for _, path := range []string{"/etc/ld.so.cache", "/etc/alternatives"} {
		if _, err := os.Stat(path); err == nil {
			args = append(args, "--ro-bind", path, path)
		}
	}
	paths := []string{"/usr/local/bin", "/usr/bin", "/bin"}
	for _, path := range strings.Split(os.Getenv("RELAY_TOOLCHAIN_ROOTS"), string(os.PathListSeparator)) {
		if path == "" {
			continue
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fail(err)
		}
		home, _ := os.UserHomeDir()
		if real == "/" || real == home || real == filepath.Dir(home) {
			return fail(errors.New("toolchain root would expose a home directory"))
		}
		args = append(args, "--ro-bind", real, real)
		paths = append(paths, filepath.Join(real, "bin"))
	}
	for _, path := range policy.ReadRoots {
		if path, err := safeReadPath(path); err == nil && !protectedPath(path, policy.ProtectedRoots) {
			args = append(args, "--ro-bind", path, path)
		}
	}
	bind := "--ro-bind"
	if role == "worker" && len(policy.WriteRoots) == 0 {
		bind = "--bind"
	}
	args = append(args, bind, cwd, cwd)
	for _, path := range policy.WriteRoots {
		args = append(args, "--bind", path, path)
	}
	gitPath := filepath.Join(cwd, ".git")
	if st, err := os.Stat(gitPath); err == nil {
		if st.IsDir() {
			args = append(args, "--tmpfs", gitPath)
		} else {
			args = append(args, "--ro-bind", "/dev/null", gitPath)
		}
	}
	// Apply private-directory masks after every project/toolchain mount.
	empty := filepath.Join(root, "private-empty")
	if err := os.Mkdir(empty, 0700); err != nil {
		return fail(err)
	}
	for _, path := range policy.ProtectedRoots {
		st, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fail(err)
		}
		if st.IsDir() {
			args = append(args, "--ro-bind", empty, path)
		} else {
			args = append(args, "--ro-bind", "/dev/null", path)
		}
	}
	// Both native callers launch with exactly s.Env (no inherited process
	// environment). Avoid --clearenv, unavailable in Ubuntu 20.04's bwrap.
	args = append(args, "--bind", scratch, scratch, "--remount-ro", "/tmp", "--remount-ro", "/", "--chdir", cwd, "--setenv", "PATH", strings.Join(paths, ":"), "--setenv", "HOME", scratch, "--setenv", "TMPDIR", scratch, "--setenv", "LANG", "C.UTF-8", "/bin/bash", "--noprofile", "--norc", "-c")
	s.Args = args
	s.Env = map[string]string{"PATH": os.Getenv("PATH")}
	return s, nil
}
