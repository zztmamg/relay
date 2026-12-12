//go:build linux || darwin

package deployment

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"

	"relay/internal/model"
)

func copyCandidate(ctx context.Context, developerUID int, source string, target *os.Root) ([]model.DeploymentFile, error) {
	developer, err := user.LookupId(strconv.Itoa(developerUID))
	if err != nil {
		return nil, errors.New("development identity does not exist")
	}
	gid, err := strconv.ParseUint(developer.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	groupIDs, err := developer.GroupIds()
	if err != nil {
		return nil, err
	}
	var groups []uint32
	for _, id := range groupIDs {
		value, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return nil, err
		}
		groups = append(groups, uint32(value))
	}
	// Read with the configured development identity, including trusted root.
	// Explicit non-root deployments retain their OS read permissions; root
	// deployments do not claim that staging isolates host secrets.
	command := exec.CommandContext(ctx, "/usr/bin/tar", "-cf", "-", "--exclude=.git", "-C", source, ".")
	command.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "HOME=" + developer.HomeDir}
	command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(developerUID), Gid: uint32(gid), Groups: groups}}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, err
	}
	files, err := extractCandidate(stdout, target)
	if err != nil {
		_ = command.Process.Kill()
	}
	waitErr := command.Wait()
	if waitErr != nil {
		return nil, errors.New("development identity could not archive the source, or the source changed while staging")
	}
	return files, err
}

func extractCandidate(reader io.Reader, target *os.Root) ([]model.DeploymentFile, error) {
	archive := tar.NewReader(reader)
	var files []model.DeploymentFile
	seen := map[string]bool{}
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := filepath.Clean(header.Name)
		if name == "." && header.Typeflag == tar.TypeDir {
			continue
		}
		if !safeRelative(name) || seen[name] {
			return nil, errors.New("candidate contains an escaping or duplicate path")
		}
		seen[name] = true
		if header.Typeflag == tar.TypeDir {
			if err := target.MkdirAll(name, 0755); err != nil {
				return nil, err
			}
			continue
		}
		if header.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("candidate requires regular files; unsupported link/special entry: %s", name)
		}
		if err := target.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return nil, err
		}
		file, err := target.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		size, copyErr := io.Copy(file, archive)
		mode := os.FileMode(0444)
		if header.Mode&0111 != 0 {
			mode = 0555
		}
		if copyErr == nil {
			copyErr = file.Chmod(mode)
		}
		if copyErr == nil {
			copyErr = file.Sync()
		}
		closeErr := file.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if size != header.Size {
			return nil, errors.New("incomplete candidate entry")
		}
		files = append(files, model.DeploymentFile{Path: name, Size: size, Mode: uint32(mode)})
	}
	// Drain tar padding so the writer's pipe completes and its exit status can
	// report files that changed during capture. No file checksums are computed.
	_, err := io.Copy(io.Discard, reader)
	return files, err
}
