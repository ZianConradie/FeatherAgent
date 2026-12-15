package client

import (
	"context"
	"errors"

	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
)

// HistoryPage is a bounded chronological slice of a transcript. Next is the
// exclusive offset for the next page; Total permits navigation to older pages.
type HistoryPage struct {
	Records       []HistoryRecord
	Offset, Total int
	HasMore       bool
}

// PagedHistoryAPI is optional to keep third-party implementations of API source-compatible.
type PagedHistoryAPI interface {
	HistoryPage(context.Context, string, int, int) (HistoryPage, error)
}

type BackwardHistoryAPI interface {
	HistoryPageBefore(context.Context, string, int, int) (HistoryPage, error)
}

func (a *GatewayAdapter) HistoryPageBefore(ctx context.Context, id string, end, limit int) (HistoryPage, error) {
	if err := ctx.Err(); err != nil {
		return HistoryPage{}, err
	}
	if a.Store == nil {
		return HistoryPage{}, errors.New("session store unavailable")
	}
	stored, err := a.Store.LoadPageBefore(id, end, limit)
	if err != nil {
		return HistoryPage{}, err
	}
	return a.convertHistoryPage(id, stored), nil
}

func (a *GatewayAdapter) HistoryPage(ctx context.Context, id string, offset, limit int) (HistoryPage, error) {
	if err := ctx.Err(); err != nil {
		return HistoryPage{}, err
	}
	if limit < 1 || limit > 1000 {
		return HistoryPage{}, errors.New("history page limit must be between 1 and 1000")
	}
	if offset < 0 {
		return HistoryPage{}, errors.New("history offset must be non-negative")
	}
	if a.Store == nil {
		return HistoryPage{}, errors.New("session store unavailable")
	}
	stored, err := a.Store.LoadPageBounded(id, offset, limit)
	if err != nil {
		return HistoryPage{}, err
	}
	return a.convertHistoryPage(id, stored), nil
}

func (a *GatewayAdapter) convertHistoryPage(id string, stored sessions.RecordPage) HistoryPage {
	out := make([]HistoryRecord, 0, len(stored.Records))
	var rd gateway.ClientRedactor
	if a.Gateway != nil {
		rd = a.Gateway.ClientRedactor(id)
	}
	for _, r := range stored.Records {
		x := HistoryRecord{ID: r.ID, Type: r.Type, At: r.At, Content: rd.Text(r.Content), ToolCallID: r.ToolCallID, ToolName: rd.Text(r.ToolName), Output: rd.Text(r.Output), Error: rd.Text(r.Error), AgentID: r.AgentID, Duration: r.Duration}
		for _, c := range r.Calls {
			x.Calls = append(x.Calls, ToolCall{c.ID, rd.Text(c.Name), rd.Arguments(c.Arguments)})
		}
		if r.Call != nil {
			x.Calls = append(x.Calls, ToolCall{r.Call.ID, rd.Text(r.Call.Name), rd.Arguments(r.Call.Arguments)})
		}
		out = append(out, x)
	}
	return HistoryPage{Records: out, Offset: stored.Offset, Total: stored.Total, HasMore: stored.HasMore}
}

type TranscriptPreviewAPI interface {
	TranscriptPreview(context.Context, string, int) ([]HistoryRecord, error)
}

func (a *GatewayAdapter) TranscriptPreview(ctx context.Context, id string, limit int) ([]HistoryRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.Store == nil {
		return nil, errors.New("session store unavailable")
	}
	records, err := a.Store.Preview(id, limit)
	if err != nil {
		return nil, err
	}
	out := make([]HistoryRecord, 0, len(records))
	var rd gateway.ClientRedactor
	if a.Gateway != nil {
		rd = a.Gateway.ClientRedactor(id)
	}
	for _, r := range records {
		x := HistoryRecord{ID: r.ID, Type: r.Type, At: r.At, Content: rd.Text(r.Content), ToolCallID: r.ToolCallID, ToolName: rd.Text(r.ToolName), Output: rd.Text(r.Output), Error: rd.Text(r.Error), AgentID: r.AgentID, Duration: r.Duration}
		for _, c := range r.Calls {
			x.Calls = append(x.Calls, ToolCall{c.ID, rd.Text(c.Name), rd.Arguments(c.Arguments)})
		}
		if r.Call != nil {
			x.Calls = append(x.Calls, ToolCall{r.Call.ID, rd.Text(r.Call.Name), rd.Arguments(r.Call.Arguments)})
		}
		out = append(out, x)
	}
	return out, nil
}

var _ TranscriptPreviewAPI = (*GatewayAdapter)(nil)

// HistoryBefore retrieves a contiguous page ending at end.
func HistoryBefore(ctx context.Context, api PagedHistoryAPI, id string, end, limit int) (HistoryPage, error) {
	if end < 0 || limit < 1 || limit > 1000 {
		return HistoryPage{}, errors.New("invalid history page bounds")
	}
	if end == 0 {
		return HistoryPage{}, nil
	}
	var page HistoryPage
	var err error
	if backward, ok := api.(BackwardHistoryAPI); ok {
		page, err = backward.HistoryPageBefore(ctx, id, end, limit)
	} else {
		page, err = api.HistoryPage(ctx, id, max(0, end-limit), min(end, limit))
	}
	if err != nil {
		return HistoryPage{}, err
	}
	if page.Offset+len(page.Records) != end || len(page.Records) == 0 {
		return HistoryPage{}, errors.New("incomplete backward history page")
	}
	return page, nil
}
