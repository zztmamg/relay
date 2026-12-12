package httpapi

import (
	"bufio"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"relay/internal/model"
)

func (s *Server) sessionStream(w http.ResponseWriter, r *http.Request, actor model.Actor, id string) {
	if s.cfg.Superagent == nil {
		writeError(w, 503, "会话服务不可用")
		return
	}
	path := "/v1/sessions/" + url.PathEscape(id) + "/follow"
	cursor := r.Header.Get("Last-Event-ID")
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	if cursor != "" {
		path += "?after=" + url.QueryEscape(cursor)
	}
	response, err := s.cfg.Superagent.Stream(r.Context(), actor, path)
	if err != nil {
		log.Printf("relay: session stream connect failed (%s): %v", id, err)
		writeError(w, 503, "会话连接失败")
		return
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		log.Printf("relay: session stream upstream status %d (%s)", response.StatusCode, id)
		writeError(w, response.StatusCode, "会话暂不可读取")
		return
	}
	f, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "无法打开实时会话")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	f.Flush()
	reader := bufio.NewReader(response.Body)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			if _, writeErr := fmt.Fprint(w, line); writeErr != nil {
				log.Printf("relay: session stream client write ended (%s): %v", id, writeErr)
				return
			}
			if line == "\n" {
				f.Flush()
			}
		}
		if err != nil {
			if r.Context().Err() == nil {
				log.Printf("relay: session stream read ended (%s): %v", id, err)
			}
			return
		}
	}
}
