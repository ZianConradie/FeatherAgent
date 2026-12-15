package client

import (
	"context"
	"errors"
)

func (a *GatewayAdapter) SearchTranscript(ctx context.Context, options SearchOptions) ([]SearchMatch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.Store == nil {
		return nil, errors.New("session store unavailable")
	}
	return a.Store.SearchContext(ctx, options)
}

var _ TranscriptSearchAPI = (*GatewayAdapter)(nil)
