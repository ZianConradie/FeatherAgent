package usage

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// Budget checks the active session against optional token and cost limits.
// Approval lasts for the remainder of the current turn.
type Budget struct {
	Tracker    *Tracker
	MaxTokens  int64
	MaxCostUSD float64
	Approve    func(context.Context, agent.BudgetInfo) (bool, error)

	mu       sync.Mutex
	approved bool
}

func (b *Budget) BeginTurn() {
	b.mu.Lock()
	b.approved = false
	b.mu.Unlock()
}

func (b *Budget) Check(ctx context.Context) error {
	if b == nil || b.Tracker == nil || (b.MaxTokens <= 0 && b.MaxCostUSD <= 0) {
		return nil
	}
	snapshot := b.Tracker.Snapshot(time.Now())
	totals := snapshot.Session
	info := agent.BudgetInfo{
		TotalTokens: totals.TotalTokens,
		CostUSD:     totals.CostUSD,
		CostKnown:   totals.CostKnown,
		MaxTokens:   b.MaxTokens,
		MaxCostUSD:  b.MaxCostUSD,
	}
	exceeded := b.MaxTokens > 0 && totals.TotalTokens > b.MaxTokens
	unknownCost := b.MaxCostUSD > 0 && totals.Calls > 0 && !totals.CostKnown
	if b.MaxCostUSD > 0 && totals.CostUSD > b.MaxCostUSD {
		exceeded = true
	}
	if !exceeded && !unknownCost {
		return nil
	}
	b.mu.Lock()
	if b.approved {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()
	if b.Approve == nil {
		return fmt.Errorf("budget exceeded and no approval surface is available")
	}
	allowed, err := b.Approve(ctx, info)
	if err != nil {
		return fmt.Errorf("budget approval: %w", err)
	}
	if !allowed {
		return fmt.Errorf("budget exceeded: continuing was denied")
	}
	b.mu.Lock()
	b.approved = true
	b.mu.Unlock()
	return nil
}
