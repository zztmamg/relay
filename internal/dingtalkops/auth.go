package dingtalkops

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"relay/internal/localconfig"
)

// AuthManager owns one browser OAuth flow; HTTP cancellation does not end OAuth.
// Only whitelisted challenge/identity fields are persisted or sent to the UI.
type AuthManager struct {
	running bool
	done    chan struct{}
	mu      sync.Mutex
	job     AuthJob
	loaded  bool
	cancel  context.CancelFunc
}
type AuthJob struct {
	Flow            string    `json:"flow,omitempty"`
	ID              string    `json:"id"`
	State           string    `json:"state"`
	URL             string    `json:"url,omitempty"`
	Code            string    `json:"code,omitempty"`
	ExpiresAt       time.Time `json:"expires_at,omitempty"`
	CorpID          string    `json:"corp_id,omitempty"`
	UserID          string    `json:"user_id,omitempty"`
	UserName        string    `json:"user_name,omitempty"`
	Error           string    `json:"error,omitempty"`
	ExpectedCorp    string    `json:"expected_corp,omitempty"`
	ExpectedProfile string    `json:"expected_profile,omitempty"`
	Revision        string    `json:"revision,omitempty"`
}

func authPath(s *localconfig.Store) string { return filepath.Join(s.PrivateDir(), "dws-auth.json") }
func activeAuth(s string) bool             { return s == "waiting" || s == "processing" }
func (a *AuthManager) persist(s *localconfig.Store) error {
	return localconfig.WritePrivate(authPath(s), a.job)
}
func (a *AuthManager) load(s *localconfig.Store) {
	if a.loaded {
		return
	}
	a.loaded = true
	b, err := os.ReadFile(authPath(s))
	if err != nil || json.Unmarshal(b, &a.job) != nil {
		a.job = AuthJob{State: "idle"}
		return
	}
	if activeAuth(a.job.State) {
		// A completed, durably recorded identity can be recovered. Never infer completion
		// from a pre-existing profile when the process died before its JSON receipt.
		if a.job.UserID != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			data, checkErr := Run(ctx, "auth", "status", "--profile", a.job.CorpID+":"+a.job.UserID, "--format", "json")
			cancel()
			var status struct {
				Authenticated bool   `json:"authenticated"`
				CorpID        string `json:"corp_id"`
				UserID        string `json:"user_id"`
			}
			if checkErr == nil && json.Unmarshal(data, &status) == nil && status.Authenticated && status.CorpID == a.job.CorpID && status.UserID == a.job.UserID {
				a.finish(s)
			} else {
				a.job.State = "failed"
				a.job.Error = "重启后未能确认授权凭据，请重新授权"
				a.job.URL = ""
				a.job.Code = ""
				_ = a.persist(s)
			}
		} else {
			a.job.State = "failed"
			a.job.Error = "服务重启，授权进程已结束，请重新发起授权"
			a.job.URL = ""
			a.job.Code = ""
			_ = a.persist(s)
		}
	}
}
func (a *AuthManager) Status(s *localconfig.Store) AuthJob {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load(s)
	if a.job.State == "success" {
		c := s.DingTalk()
		if (c.CorpID != "" && c.CorpID != a.job.CorpID) || c.DWSProfile != a.job.CorpID+":"+a.job.UserID {
			return AuthJob{State: "idle"}
		}
	}
	return a.job
}
func (a *AuthManager) Start(s *localconfig.Store) (AuthJob, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load(s)
	if activeAuth(a.job.State) {
		return a.job, nil
	}
	if a.running {
		return a.job, errors.New("上一授权进程正在退出，请稍后重试")
	}
	c := s.DingTalk()
	if c.ClientID == "" {
		return a.job, errors.New("请先保存钉钉应用 Client ID 配置")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	a.cancel = cancel
	a.done = make(chan struct{})
	a.job = AuthJob{ID: uuid.NewString(), Flow: "browser", State: "processing", ExpiresAt: time.Now().Add(5 * time.Minute), ExpectedCorp: c.CorpID, ExpectedProfile: c.DWSProfile, Revision: c.Revision}
	if err := a.persist(s); err != nil {
		cancel()
		a.job.State = "failed"
		a.job.Error = "无法保存授权状态"
		close(a.done)
		return a.job, errors.New("无法保存授权状态")
	}
	a.running = true
	go a.login(ctx, s, a.job.ID, c)
	return a.job, nil
}
func (a *AuthManager) Cancel(s *localconfig.Store, id string) (AuthJob, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load(s)
	if id != a.job.ID {
		return a.job, errors.New("授权任务已变化，请刷新")
	}
	if activeAuth(a.job.State) {
		if a.cancel != nil {
			a.cancel()
		}
		a.job.State = "cancelled"
		a.job.URL = ""
		a.job.Code = ""
		return a.job, a.persist(s)
	}
	return a.job, nil
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
var challengeURL = regexp.MustCompile(`https://[^\s│]+`)

// boundedOutput never logs raw CLI output, including errors and tokens.
type boundedOutput struct{ bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 1<<20 {
		return 0, errors.New("DWS output exceeded limit")
	}
	return b.Buffer.Write(p)
}
func (a *AuthManager) login(ctx context.Context, s *localconfig.Store, id string, c localconfig.DingTalk) {
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.running = false
		close(a.done)
		if a.job.ID == id && a.cancel != nil {
			a.cancel()
			a.cancel = nil
		}
	}()
	version, err := Run(ctx, "--version")
	if err != nil || !supportedVersion(version) {
		a.fail(s, id, "failed", "需要 DWS v1.0.59 或更新版本才能解析网页授权协议")
		return
	}
	selector := c.DWSProfile
	if selector == "" {
		selector = c.CorpID
	}
	loginArgs := []string{"auth", "login", "--no-browser"}
	if selector != "" {
		loginArgs = append(loginArgs, "--profile", selector)
	}
	loginArgs = append(loginArgs, "--format", "json", "--yes")
	cmd := exec.CommandContext(ctx, "dws", loginArgs...)
	cmd.Env = append(os.Environ(), "DWS_LANG=zh", "NO_COLOR=1")
	cmd.WaitDelay = 2 * time.Second
	pipe, err := cmd.StderrPipe()
	if err != nil {
		a.fail(s, id, "failed", "无法启动授权进程")
		return
	}
	parseDeadline := time.AfterFunc(45*time.Second, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.job.ID == id && activeAuth(a.job.State) && a.job.URL == "" {
			a.job.State = "failed"
			a.job.Error = "未能识别 DWS 授权页面，请检查网络和 CLI 版本"
			a.job.URL = ""
			a.job.Code = ""
			if a.cancel != nil {
				a.cancel()
			}
			_ = a.persist(s)
		}
	})
	defer parseDeadline.Stop()
	var output boundedOutput
	cmd.Stdout = &output
	if err = cmd.Start(); err != nil {
		a.fail(s, id, "failed", "无法启动 DWS，请检查安装")
		return
	}
	// Reader is joined before Wait; no raw diagnostic is retained.
	scanner := bufio.NewScanner(io.LimitReader(pipe, 1<<20))
	scanner.Buffer(make([]byte, 4096), 64<<10)
	reason := "授权未完成，请检查网络或在钉钉页面查看原因后重新授权"
	for scanner.Scan() {
		line := ansi.ReplaceAllString(scanner.Text(), "")
		if r := KnownFailure(line); r != "" {
			reason = r
		}
		a.mu.Lock()
		if a.job.ID == id && activeAuth(a.job.State) {
			if u := challengeURL.FindString(line); u != "" {
				if validBrowserAuthorizationURL(u) {
					a.job.URL = u
					a.job.State = "waiting"
				}
			}

			if e := a.persist(s); e != nil {
				if a.cancel != nil {
					a.cancel()
				}
				reason = "无法保存授权状态"
			}
		}
		a.mu.Unlock()
	}
	if scanner.Err() != nil {
		a.mu.Lock()
		if a.cancel != nil {
			a.cancel()
		}
		a.mu.Unlock()
	}
	err = cmd.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.job.ID != id || !activeAuth(a.job.State) {
		return
	}
	a.job.URL = ""
	a.job.Code = ""
	if err != nil || scanner.Err() != nil {
		a.job.State = "failed"
		a.job.Error = reason
		if ctx.Err() == context.DeadlineExceeded || (!a.job.ExpiresAt.IsZero() && time.Now().After(a.job.ExpiresAt)) {
			a.job.State = "expired"
			a.job.Error = "授权已过期，请重新发起"
		}
		_ = a.persist(s)
		return
	}
	var result struct {
		Success  bool   `json:"success"`
		Valid    bool   `json:"token_valid"`
		CorpID   string `json:"corp_id"`
		UserID   string `json:"user_id"`
		UserName string `json:"user_name"`
	}
	if json.Unmarshal(output.Bytes(), &result) != nil || !result.Success || !result.Valid || result.CorpID == "" || result.UserID == "" {
		a.job.State = "failed"
		a.job.Error = "DWS 返回格式或账号信息不完整，未绑定授权"
		_ = a.persist(s)
		return
	}
	a.job.CorpID = result.CorpID
	a.job.UserID = result.UserID
	a.job.UserName = result.UserName
	if a.persist(s) != nil {
		a.job.State = "failed"
		a.job.Error = "无法保存授权回执"
		return
	}
	a.finish(s)
}
func (a *AuthManager) finish(s *localconfig.Store) {
	a.job.URL = ""
	a.job.Code = ""
	if err := s.BindDWSProfile(a.job.Revision, a.job.ExpectedCorp, a.job.ExpectedProfile, a.job.CorpID, a.job.UserID); err != nil {
		a.job.State = "failed"
		a.job.Error = err.Error()
	} else {
		a.job.State = "success"
		a.job.Error = ""
	}
	_ = a.persist(s)
}
func (a *AuthManager) fail(s *localconfig.Store, id, state, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.job.ID == id && activeAuth(a.job.State) {
		a.job.State = state
		a.job.Error = reason
		a.job.URL = ""
		a.job.Code = ""
		_ = a.persist(s)
	}
}

// Close stops the child before graceful server shutdown completes.
func (a *AuthManager) Close() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	done := a.done
	a.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
}

// Accept the native CLI's official OAuth URL with its local callback, not an
// unrelated documentation URL printed in diagnostics.
func validBrowserAuthorizationURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !(u.Hostname() == "dingtalk.com" || strings.HasSuffix(u.Hostname(), ".dingtalk.com")) {
		return false
	}
	q := u.Query()
	callback, err := url.Parse(q.Get("redirect_uri"))
	return err == nil && callback.Scheme == "http" && callback.Hostname() == "127.0.0.1" && callback.Port() != "" && callback.User == nil && q.Get("client_id") != "" && q.Get("response_type") == "code"
}
