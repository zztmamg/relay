package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"relay/internal/engine"
	"relay/internal/store"
)

func TestLoginStateBearerAndCSRF(t *testing.T) {
	root := t.TempDir()
	runHTTPTest(t, root, "git", "init", "-b", "main")
	runHTTPTest(t, root, "git", "config", "user.name", "Test")
	runHTTPTest(t, root, "git", "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runHTTPTest(t, root, "git", "add", "README.md")
	runHTTPTest(t, root, "git", "commit", "-m", "base")
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	srv := httptest.NewServer(New(e, Config{OwnerToken: "owner-secret", MemberToken: "member-secret"}))
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := srv.Client()
	client.Jar = jar
	loginBody, _ := json.Marshal(map[string]string{"token": "owner-secret"})
	crossLogin, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/login", bytes.NewReader(loginBody))
	crossLogin.Header.Set("Origin", "https://evil.example")
	crossResponse, err := client.Do(crossLogin)
	if err != nil {
		t.Fatal(err)
	}
	if crossResponse.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin login accepted: %d", crossResponse.StatusCode)
	}
	_ = crossResponse.Body.Close()
	res, err := client.Post(srv.URL+"/api/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("login status %d", res.StatusCode)
	}
	_ = res.Body.Close()
	res, err = client.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("state status %d", res.StatusCode)
	}
	_ = res.Body.Close()
	// A cross-origin browser mutation is rejected even with a valid cookie.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/commands", bytes.NewReader([]byte(`{"type":"settings.update","payload":{"max_parallel":2}}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status %d", res.StatusCode)
	}
	_ = res.Body.Close()
	// Local IM callers can use the bearer path without a browser cookie.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/commands", bytes.NewReader([]byte(`{"type":"settings.update","payload":{"max_parallel":2}}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer owner-secret")
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("bearer command status %d: %s", res.StatusCode, body)
	}
	_ = res.Body.Close()
}

func runHTTPTest(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}
