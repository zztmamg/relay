package mcpbridge

import (
	"errors"
	"io"
	"net/http"
)

// This transport sends fixed, control-plane-only authentication to exactly one
// configured endpoint. SDK-added session/protocol headers remain authoritative.
// Redirects, ambient HTTP proxy credentials, cookies and OAuth step-up flows do
// not expand the configured tool identity.
type authenticatedTransport struct {
	base     http.RoundTripper
	endpoint string
	headers  map[string]string
}

func (t *authenticatedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() != t.endpoint {
		return nil, errors.New("MCP request escaped its configured endpoint")
	}
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	for k, v := range t.headers {
		clone.Header.Set(k, v)
	}
	res, err := t.base.RoundTrip(clone)
	if err != nil {
		return nil, errors.New("MCP transport unavailable")
	}
	if res.Body != nil {
		res.Body = &limitedBody{ReadCloser: res.Body, remaining: maxJSON}
	}
	return res, nil
}

type limitedBody struct {
	io.ReadCloser
	remaining int
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, errors.New("MCP response exceeds size limit")
	}
	if len(p) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= n
	return n, err
}
