package execnode

import (
	"context"
	"errors"

	"relay/internal/wikifs"
)

var ErrWikiUnsupported = errors.New("请更新节点上的 relay-node，当前版本不支持这项 Wiki 操作")

// A distinct RPC kind lets older nodes reject the request before executing
// any Git operation. Checking a version on the response would be too late.
const WikiMarkdownRPC = "wiki-markdown"

func (c Client) Wiki(ctx context.Context, call wikifs.Call) (wikifs.Result, error) {
	kind := WikiMarkdownRPC
	switch call.Operation {
	case "read", "search", "show":
		kind = "wiki"
	}
	result, err := c.exchange(ctx, Packet{Kind: kind, Wiki: &call})
	if err != nil {
		// What a component from before the Wiki answers to a request it does not know.
		if err.Error() == "unsupported node request" {
			return wikifs.Result{}, ErrWikiUnsupported
		}
		return wikifs.Result{}, err
	}
	if result.WikiResult == nil || result.WikiResult.Protocol != wikifs.Protocol {
		return wikifs.Result{}, ErrWikiUnsupported
	}
	return *result.WikiResult, nil
}
