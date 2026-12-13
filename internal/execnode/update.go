package execnode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// UpdateComponent replaces the Relay program on a joined node with the one
// this control host ships. As in sub2api's self-update, the node fetches the
// new program itself (a compressed copy from the Relay site, which nodes reach
// quickly), checks it, and only then renames it into place. Pushing it from
// the control host over SSH took minutes on a home connection.
//
// The running program is never touched until the new one has passed on the
// node itself:
//
//  1. downloaded under another name, its SHA-256 must equal the one computed
//     here from the file this control host serves;
//  2. on macOS it is signed ad hoc, because the system kills an unsigned
//     program at its first launch;
//  3. it must answer "info" with this release's exact component version;
//  4. only then is it renamed into place, the old one kept beside it as
//     relay-node-bin.previous.
//
// Any failure leaves the old program untouched. origin is the Relay site's
// public address, e.g. https://relay.example.com.
func (c Client) UpdateComponent(ctx context.Context, artifacts, origin string, progress ...func(string)) (Info, error) {
	step := func(text string) {
		if len(progress) > 0 && progress[0] != nil {
			progress[0](text)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	step("正在连接节点")
	before := c.Inspect(ctx)
	if before.Status != "online" {
		return before, fmt.Errorf("%w: 节点暂时连接不上，没有更新", ErrNodeUnavailable)
	}
	if before.ComponentVersion == ComponentVersion {
		return before, nil
	}
	if before.ComponentVersion > ComponentVersion {
		return before, errors.New("节点组件比服务端提供的版本更新，已保留当前版本")
	}
	if !strings.HasSuffix(c.Node.Binary, "/relay-node") {
		return before, errors.New("这个节点的 Relay 程序不在标准位置，无法自动更新")
	}
	name := "relay-node-" + before.OS + "-" + before.Arch
	program, err := os.Open(filepath.Join(artifacts, name))
	if err != nil {
		return before, fmt.Errorf("控制主机上没有适用于 %s/%s 的节点程序", before.OS, before.Arch)
	}
	hash := sha256.New()
	size, err := io.Copy(hash, program)
	program.Close()
	if err != nil || size == 0 {
		return before, errors.New("读取控制主机上的节点程序失败")
	}
	want := hex.EncodeToString(hash.Sum(nil))
	if _, err := os.Stat(filepath.Join(artifacts, name+".gz")); err != nil {
		return before, errors.New("控制主机上缺少压缩的节点程序，请重新部署 Relay")
	}
	url := strings.TrimRight(origin, "/") + "/api/node-artifacts/" + name + ".gz"
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return before, errors.New("无法确定 Relay 的访问地址")
	}

	target := c.Node.Binary + "-bin"
	staged, previous := target+".new", target+".previous"
	// Match the complete JSON integer, so e.g. v10 cannot stand in for v1.
	versionPattern := fmt.Sprintf(`"component_version"[[:space:]]*:[[:space:]]*%d[[:space:]]*[,}]`, ComponentVersion)
	step("节点正在下载并检查新程序")
	// One command on the node: download, check, sign, try, swap. It prints
	// OK only when every step passed; the old program is untouched otherwise.
	script := "set -e; f=" + quote(staged) + "; t=" + quote(target) + "; p=" + quote(previous) + "; " +
		"trap 'rm -f \"$f\"' EXIT; " +
		"curl -fsSL --proto '=https,http' --max-time 120 --retry 2 " + quote(url) + " | gunzip > \"$f\" || { echo DOWNLOAD_FAILED; exit 2; }; " +
		"chmod 755 \"$f\"; " +
		"if command -v sha256sum >/dev/null 2>&1; then got=$(sha256sum \"$f\" | cut -d' ' -f1); else got=$(shasum -a 256 \"$f\" | cut -d' ' -f1); fi; " +
		"[ \"$got\" = " + quote(want) + " ] || { echo SIZE_MISMATCH; exit 3; }; " +
		"if [ \"$(uname -s)\" = Darwin ]; then codesign --force --sign - \"$f\" >/dev/null 2>&1 || { echo SIGN_FAILED; exit 4; }; fi; " +
		"reply=$(printf '%s\\n' '{\"kind\":\"info\"}' | \"$f\" rpc) || { echo NOT_ANSWERING; exit 5; }; " +
		"printf '%s\\n' \"$reply\" | grep -Eq " + quote(versionPattern) + " || { echo VERSION_MISMATCH; exit 6; }; " +
		"if [ -e \"$t\" ]; then cp -p \"$t\" \"$p\"; fi; mv -f \"$f\" \"$t\"; trap - EXIT; echo OK"
	out, err := c.command(ctx, script).Output()
	if err != nil || !strings.Contains(string(out), "OK") {
		reason := "新程序在节点上没有通过检查"
		switch {
		case strings.Contains(string(out), "DOWNLOAD_FAILED"):
			reason = "节点下载新程序失败，请确认节点能访问 " + strings.TrimRight(origin, "/")
		case strings.Contains(string(out), "SIZE_MISMATCH"):
			reason = "节点下载的新程序与控制主机上的不一致"
		case strings.Contains(string(out), "SIGN_FAILED"):
			reason = "新程序在这台 Mac 上无法签名"
		case strings.Contains(string(out), "NOT_ANSWERING"):
			reason = "新程序在节点上启动后没有正常应答"
		case strings.Contains(string(out), "VERSION_MISMATCH"):
			reason = "新程序未返回预期的 Relay 节点组件版本"
		case ctx.Err() != nil:
			reason = "更新超时"
		}
		return before, errors.New(reason + "；节点上原来的程序没有改动")
	}
	step("正在确认")
	after := c.Inspect(ctx)
	if after.Status == "online" && after.ComponentVersion == ComponentVersion {
		return after, nil
	}
	// It passed its check on the node a moment ago, so this is not expected;
	// restore the old one without relying on the new one answering.
	if err := c.command(ctx, "set -e; test -s "+quote(previous)+"; mv -f "+quote(previous)+" "+quote(target)).Run(); err != nil {
		return after, errors.New("更新后未确认组件版本，自动恢复未成功，请检查节点")
	}
	return c.Inspect(ctx), errors.New("更新后未确认组件版本，已恢复原来的程序")
}
