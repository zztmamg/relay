package dingtalkops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

type robotTransport func(*http.Request) (*http.Response, error)

func (f robotTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestMarkdownPartsPreserveEntireAnswerWithinWireBudget(t *testing.T) {
	for _, body := range []string{strings.Repeat("中文🧪\\\"\n", 5000), "```go\n" + strings.Repeat("fmt.Println(\"中文\")\n", 3000) + "```\n完毕", strings.Repeat("单行", 5000)} {
		parts := MarkdownParts(body, 12000)
		var reconstructed strings.Builder
		if len(parts) < 2 {
			t.Fatal("expected splitting")
		}
		for _, part := range parts {
			reconstructed.WriteString(part.Content)
			wire, _ := json.Marshal(map[string]string{"title": part.Text, "text": part.Text})
			if len(wire) > 12000 || !utf8.ValidString(part.Text) {
				t.Fatal("invalid wire", len(wire))
			}
		}
		if reconstructed.String() != body {
			t.Fatal("answer changed")
		}
	}
}
func TestRobotLostPartIsHeldAndReconciledWithoutRepeatingPreviousPart(t *testing.T) {
	store := testStore(t)
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	sent := []string{}
	lose := true
	http.DefaultTransport = robotTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "accessToken") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"accessToken":"fixture"}`))}, nil
		}
		var body struct {
			Param string `json:"msgParam"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, body.Param)
		if len(sent) == 2 && lose {
			return nil, errors.New("lost response")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"processQueryKey":"receipt"}`))}, nil
	})
	body := strings.Repeat("中文详细解释。", 1000)
	if err := SendRobotOnce(context.Background(), store, "notice", "group", "", body); !IsUnknown(err) {
		t.Fatal(err)
	}
	if err := SendRobotOnce(context.Background(), store, "notice", "group", "", body); !IsUnknown(err) || len(sent) != 2 {
		t.Fatal("unknown retried", err, len(sent))
	}
	j, err := LoadJob(store, "notice")
	if err != nil || j.NextPart != 1 {
		t.Fatal(j, err)
	}
	// The operator confirmed that the ambiguous second part actually arrived.
	if _, err := ReconcileGroup(context.Background(), store, nil, "notice", "", true, false); err != nil {
		t.Fatal(err)
	}
	lose = false
	if err := SendRobotOnce(context.Background(), store, "notice", "group", "", body); err != nil {
		t.Fatal(err)
	}
	if len(sent) != len(MarkdownParts(body, 12000)) {
		t.Fatal("confirmed part repeated", len(sent))
	}
	if err := SendRobotOnce(context.Background(), store, "notice", "group", "", body); err != nil {
		t.Fatal(err)
	}
}
