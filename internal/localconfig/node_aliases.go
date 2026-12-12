package localconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A node name becomes an SSH Host alias on the control host. It must not
// contain a dot: a machine that reports "github.com" as its hostname would
// otherwise redirect the control host's own ssh and git for that name to
// itself. Aliases saved before this rule keep working until they are renamed.
var nodeAlias = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)

// Keep previous aliases on the same native Host entry: live SSH providers may
// still hold an older name, and must keep reaching the same execution world.
func renamedSSHConfig(content []byte, oldAlias, newAlias string) ([]byte, error) {
	lines := strings.Split(string(content), "\n")
	index := -1
	var aliases []string
	var comment string
	for i, line := range lines {
		body, trailing, hasComment := strings.Cut(line, "#")
		fields := strings.Fields(body)
		if len(fields) < 2 || !strings.EqualFold(fields[0], "Host") {
			continue
		}
		old, collision := false, false
		for _, alias := range fields[1:] {
			old = old || strings.EqualFold(alias, oldAlias)
			collision = collision || strings.EqualFold(alias, newAlias)
		}
		if !old {
			if collision {
				return nil, errors.New("该名称已被其他 SSH 别名使用，未修改节点")
			}
			continue
		}
		if index >= 0 {
			return nil, errors.New("SSH 别名存在多个定义，未修改节点")
		}
		index, aliases = i, fields[1:]
		if hasComment {
			comment = " #" + trailing
		}
	}
	if index < 0 {
		return nil, errors.New("未在受管 SSH 配置中找到该节点别名，未修改节点")
	}
	names := []string{newAlias}
	for _, alias := range aliases {
		if !strings.EqualFold(alias, newAlias) {
			names = append(names, alias)
		}
	}
	indent := lines[index][:len(lines[index])-len(strings.TrimLeft(lines[index], " \t"))]
	lines[index] = indent + "Host " + strings.Join(names, " ") + comment
	return []byte(strings.Join(lines, "\n")), nil
}

func renamedRuntimeConfig(content []byte, id, host string) ([]byte, bool, error) {
	var config map[string]any
	if json.Unmarshal(content, &config) != nil {
		return nil, false, errors.New("DSH 节点配置无法读取，未修改节点")
	}
	nodes, _ := config["nodes"].([]any)
	for _, value := range nodes {
		node, _ := value.(map[string]any)
		if node["id"] != id {
			continue
		}
		ssh, ok := node["ssh"].(map[string]any)
		if !ok {
			return nil, false, errors.New("DSH 节点缺少 SSH 配置，未修改节点")
		}
		ssh["host"] = host
		updated, err := json.MarshalIndent(config, "", "  ")
		return append(updated, '\n'), true, err
	}
	// Registration does not install a DSH execution environment for a new node.
	return content, false, nil
}

func (s *Store) persistNodeRenameLocked(data Data, index int) error {
	node := &data.Nodes[index]
	name := node.DisplayName()
	if !nodeAlias.MatchString(name) {
		return errors.New("远程节点名称同时用作 SSH 别名，请使用字母、数字、下划线或连字符，不能含点号，最多 63 个字符")
	}
	if !filepath.IsAbs(data.NodeSSHConfig) {
		return errors.New("当前部署尚未配置受管 SSH 别名文件，名称未保存")
	}
	parts := strings.SplitN(node.SSHHost, "@", 2)
	user, oldAlias := "root", parts[0]
	if len(parts) == 2 {
		user, oldAlias = parts[0], parts[1]
	}
	node.SSHHost = user + "@" + name
	beforeSSH, err := os.ReadFile(data.NodeSSHConfig)
	if err != nil {
		return errors.New("无法读取受管 SSH 别名文件，名称未保存")
	}
	afterSSH, err := renamedSSHConfig(beforeSSH, oldAlias, name)
	if err != nil {
		return err
	}
	type change struct {
		path          string
		before, after []byte
	}
	changes := []change{{data.NodeSSHConfig, beforeSSH, afterSSH}}
	if data.NodeRuntimeConfig != "" {
		if !filepath.IsAbs(data.NodeRuntimeConfig) {
			return errors.New("DSH 节点配置路径无效，名称未保存")
		}
		before, err := os.ReadFile(data.NodeRuntimeConfig)
		if err != nil {
			return errors.New("无法读取 DSH 节点配置，名称未保存")
		}
		after, changed, err := renamedRuntimeConfig(before, node.ID, node.SSHHost)
		if err != nil {
			return err
		}
		if changed {
			changes = append(changes, change{data.NodeRuntimeConfig, before, after})
		}
	}
	applied := 0
	rollback := func() error {
		var failures []error
		for i := applied - 1; i >= 0; i-- {
			failures = append(failures, writePrivateBytes(changes[i].path, changes[i].before))
		}
		return errors.Join(failures...)
	}
	for _, change := range changes {
		if err := writePrivateBytes(change.path, change.after); err != nil {
			if rollback() != nil {
				return errors.New("连接配置更新失败且部分配置未能还原，名称未保存")
			}
			return errors.New("连接配置更新失败，名称未保存")
		}
		applied++
	}
	if err := s.persistLocked(data); err != nil {
		if rollback() != nil {
			return errors.New("名称保存失败且部分连接配置未能还原")
		}
		return errors.New("名称保存失败，连接配置已还原")
	}
	return nil
}
