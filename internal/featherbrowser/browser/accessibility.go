package browser

import (
	"context"
	"encoding/json"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
)

// AccessibleNode is a compact role/name pair from Chromium's accessibility tree.
type AccessibleNode struct {
	Role string `json:"role"`
	Name string `json:"name,omitempty"`
}

// Accessibility returns a bounded projection of the root frame's accessibility tree.
func (s *Session) Accessibility(ctx context.Context, id string) ([]AccessibleNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.get(id)
	if err != nil {
		return nil, err
	}
	if s.chrome == nil {
		return nil, ErrEngine
	}
	op, done := operation(t.ctx, ctx, s.timeout)
	defer done()
	depth := int64(6)
	r, err := cdp.Call(op, chromedp.FromContext(t.ctx).Target, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{Depth: &depth})
	if err != nil {
		return nil, err
	}
	out := make([]AccessibleNode, 0, min(len(r.Nodes), 200))
	for _, n := range r.Nodes {
		if n == nil || n.Ignored || n.Role == nil {
			continue
		}
		var role, name string
		_ = json.Unmarshal(n.Role.Value, &role)
		if n.Name != nil {
			_ = json.Unmarshal(n.Name.Value, &name)
		}
		if role == "" {
			continue
		}
		out = append(out, AccessibleNode{Role: limitRunes(role, 64), Name: limitRunes(name, 128)})
		if len(out) == 200 {
			break
		}
	}
	return out, nil
}
