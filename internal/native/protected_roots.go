package native

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ProtectedRoots are operator-owned private directories, resolved on the
// execution host. They cannot be supplied or widened by model tool arguments.
type CommandSandboxPolicy struct {
	WriteRoots     []string
	ReadRoots      []string
	ProtectedRoots []string
}

func canonicalProtectedRoots(paths []string) ([]string, error) {
	result := []string{}
	seen := map[string]bool{}
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return nil, errors.New("protected root cannot be empty")
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		// Retain protection for configured paths that have not been created yet.
		parent := abs
		tail := []string{}
		for {
			if _, err = os.Lstat(parent); err == nil {
				break
			}
			if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			if parent == filepath.Dir(parent) {
				return nil, err
			}
			tail = append(tail, filepath.Base(parent))
			parent = filepath.Dir(parent)
		}
		real, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return nil, err
		}
		for i := len(tail) - 1; i >= 0; i-- {
			real = filepath.Join(real, tail[i])
		}
		if !seen[real] {
			result = append(result, real)
			seen[real] = true
		}
	}
	return result, nil
}
func withinRoot(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+string(os.PathSeparator))
}
func protectedPath(path string, roots []string) bool {
	for _, root := range roots {
		if withinRoot(path, root) {
			return true
		}
	}
	return false
}
