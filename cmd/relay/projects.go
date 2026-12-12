package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"relay/internal/engine"
	"relay/internal/model"
)

// The CLI uses the public API and its normal identity checks. It never
// initializes a local engine or connects to the database.
func projectCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(stdout, "relay project create --name <项目名称> [--workspace <空间 ID>] [--node <节点 ID>] [--directory <绝对路径>] [--id <重试用项目 ID>]")
		return nil
	}
	if args[0] != "create" {
		return errors.New("项目子命令仅支持 create")
	}
	var in engine.ProductProjectInput
	fs := flag.NewFlagSet("relay project create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&in.Name, "name", "", "项目名称（必填）")
	fs.StringVar(&in.Description, "description", "", "项目说明")
	fs.StringVar(&in.ID, "id", "", "项目 ID。为重试指定同一个 ID 可避免重复建项")
	fs.StringVar(&in.WorkspaceID, "workspace", "", "个人空间 ID。只有一个空间时自动选择")
	fs.StringVar(&in.NodeID, "node", "", "目标节点 ID，留空使用项目默认节点")
	fs.StringVar(&in.Directory, "directory", "", "目标节点上的绝对目录，留空使用节点默认目录")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || strings.TrimSpace(in.Name) == "" {
		return errors.New("请用 --name 指定项目名称，详见 relay project create --help")
	}
	raw := strings.TrimRight(strings.TrimSpace(os.Getenv("RELAY_URL")), "/")
	if raw == "" {
		raw = "http://127.0.0.1:7700"
	}
	base, err := url.Parse(raw)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" ||
		!(base.Scheme == "https" || base.Scheme == "http" && (base.Hostname() == "localhost" || net.ParseIP(base.Hostname()).IsLoopback())) {
		return errors.New("RELAY_URL 须为 HTTPS 工作台地址或本机回环地址")
	}
	token := strings.TrimSpace(os.Getenv("RELAY_OWNER_TOKEN"))
	if token == "" {
		return errors.New("请在本机环境变量中设置 RELAY_OWNER_TOKEN")
	}
	client := &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	api := func(method, path string, body any, out any) error {
		var reader io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				return err
			}
			reader = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, base.JoinPath(path).String(), reader)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("无法确认工作台响应，%w", err)
		}
		defer resp.Body.Close()
		dec := json.NewDecoder(io.LimitReader(resp.Body, 2<<20))
		if resp.StatusCode != http.StatusOK {
			var message struct {
				Error string `json:"error"`
			}
			_ = dec.Decode(&message)
			return fmt.Errorf("工作台返回 HTTP %d %s", resp.StatusCode, strings.ReplaceAll(message.Error, token, "[已隐藏]"))
		}
		return dec.Decode(out)
	}
	if in.WorkspaceID == "" {
		var resp struct {
			Workspaces []model.PersonalWorkspace `json:"workspaces"`
		}
		if err := api("GET", "api/workspaces", nil, &resp); err != nil {
			return err
		}
		if len(resp.Workspaces) != 1 {
			for _, w := range resp.Workspaces {
				fmt.Fprintf(stderr, "%s  %q\n", w.ID, w.Name)
			}
			return errors.New("请用 --workspace 指定要关联的个人空间 ID")
		}
		in.WorkspaceID = resp.Workspaces[0].ID
	}
	if in.ID == "" {
		in.ID = uuid.NewString()
	}
	var project model.Project
	if err := api("POST", "api/projects", in, &project); err != nil {
		return fmt.Errorf("%w。重试时沿用 --id %s", err, in.ID)
	}
	if project.ID != in.ID || project.Path == "" {
		return fmt.Errorf("工作台返回的项目信息不完整，请先核对项目 %s", in.ID)
	}
	return json.NewEncoder(stdout).Encode(map[string]string{"id": project.ID, "name": project.Name, "workspaceId": in.WorkspaceID, "nodeId": project.NodeID, "directory": project.Path})
}
