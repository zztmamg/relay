package execnode

import (
	"context"
	"errors"

	"relay/internal/wikifs"
)

// ErrWikiUnsupported: the Relay component on the node predates the Wiki.
// Joining a node installs the component once; nothing updates it afterwards,
// so the message says what is wrong without promising a button that does not
// exist.
var ErrWikiUnsupported = errors.New("这个节点上的 Relay 组件是旧版本，还不支持 Wiki；需要先更新该节点的 Relay 组件")

func (c Client) Wiki(ctx context.Context, call wikifs.Call) (wikifs.Result, error) {
	result, err := c.exchange(ctx, Packet{Kind: "wiki", Wiki: &call})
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
