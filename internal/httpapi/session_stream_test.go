package httpapi

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/model"
	"relay/internal/superagent"
)

func TestSessionStreamForwardsCursorAndFrames(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-stream-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "r.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	upstream := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after") != "129" || r.Header.Get("X-Relay-Actor") != "owner" {
			t.Errorf("lost stream cursor/identity: %s", r.URL)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "id: 130\ndata: {\"type\":\"stream\",\"content\":[{\"type\":\"text\",\"text\":\"完整回复\"}]}\n\n")
	})}
	go upstream.Serve(listener)
	defer upstream.Shutdown(context.Background())
	s := &Server{cfg: Config{Superagent: superagent.New(path)}}
	req := httptest.NewRequest("GET", "/api/sessions/session/follow?after=4", nil)
	req.Header.Set("Last-Event-ID", "129")
	res := httptest.NewRecorder()
	s.sessionStream(res, req, model.Actor{ID: "owner", Role: model.RoleOwner}, "session")
	if res.Code != 200 || !strings.Contains(res.Body.String(), "id: 130") || !strings.Contains(res.Body.String(), "完整回复") {
		t.Fatal(res.Code, res.Body.String())
	}
	if res.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatal("proxy buffering enabled")
	}
}
