// Package contextengine adds progressive context compaction coordination to
// the v0.6.0 Context Engine without invalidating the existing pass-through
// request contract. It preserves active objectives, user constraints, recent
// messages, unresolved errors, tool-call integrity and important decisions
// across repeated compaction, cancellation, failures, restart and recall.
package contextengine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
)

// Preservation categories are the canonical set of categories that progressive
// context compaction must retain.
const (
	PreserveActiveObjectives   = agent.PreserveActiveObjectives
	PreserveUserConstraints    = agent.PreserveUserConstraints
	PreserveRecentMessages     = agent.PreserveRecentMessages
	PreserveUnresolvedErrors   = agent.PreserveUnresolvedErrors
	PreserveToolCallIntegrity  = agent.PreserveToolCallIntegrity
	PreserveImportantDecisions = agent.PreserveImportantDecisions
	PreserveArchiveRecall      = agent.PreserveArchiveRecall
)

// PreservationRule describes one category that progressive compaction must
// keep available either in model-facing context or through archive + recall.
type PreservationRule = agent.PreservationRule

// CompactionStrategy describes how a progressive compaction pass should treat
// the current session context. It is advisory to the real model-facing
// compactor; the coordinator records and bounds the outcome.
type CompactionStrategy struct {
	// SessionID is the session this strategy applies to.
	SessionID string
	// Reason is the trigger that produced this suggestion (threshold, overflow,
	// scheduled, manual, resume, subagent_sync).
	Reason string
	// SuggestedSummary is a deterministic, bounded hint for the model-facing
	// summary. It is never treated as authoritative.
	SuggestedSummary string
	// SuggestedSummaryTokens is the estimated token cost of SuggestedSummary.
	SuggestedSummaryTokens int
	// SuggestedSummarySource is the source of the hint.
	SuggestedSummarySource string
	// Preserve is the ordered set of categories that must survive this pass.
	Preserve []PreservationRule
	// MaxRemoved is the maximum number of original records this pass may
	// remove from model-facing context.
	MaxRemoved int
	// Expiry is the time after which this strategy is stale.
	Expiry time.Time

	// recordCount is the number of records the strategy was based on.
	recordCount int
}

// CompactionCoordinatorOptions configures a coordinator.
type CompactionCoordinatorOptions struct {
	// Engine is the session ContextEngine used to record compaction events.
	Engine ContextEngine
	// SessionID scopes the coordinator to one session.
	SessionID string
	// ContextWindow is the session's configured model context window in tokens.
	ContextWindow int
	// CompactAt is the session's compaction trigger as a fraction of the window.
	CompactAt float64
	// KeepRecent is the minimum number of recent messages that must remain in
	// model-facing context after a compaction pass.
	KeepRecent int
	// RecentTurnBoundary is the minimum number of recent paired turns that must
	// be preserved as model-facing context. If zero, KeepRecent is used.
	RecentTurnBoundary int
	// MaxConsecutiveFailedCompactions is the maximum number of consecutive
	// failed or cancelled compaction attempts before the coordinator stops
	// suggesting new passes for the current trigger condition.
	MaxConsecutiveFailedCompactions int
	// EnableArchivePreservation gates model-facing replacement on original
	// records remaining available through the persistent archive.
	EnableArchivePreservation bool
	// Archive is the session archive used to preserve original records before
	// model-facing context is replaced. It is required when
	// EnableArchivePreservation is true.
	Archive *archive.ArchiveSession
	// SuggestedSummaryBuilder builds the bounded deterministic hint.
	SuggestedSummaryBuilder func(sessionID string, attempt int, preserve []PreservationRule) string
	// SuggestedSummarySource labels the summary hint source.
	SuggestedSummarySource string
}

// ProgressiveCompactionCoordinator coordinates progressive compaction for one
// session. It is safe for concurrent use within a session.
type ProgressiveCompactionCoordinator struct {
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	engine    ContextEngine
	sessionID string
	options   CompactionCoordinatorOptions
	closed    bool

	lastStrategy        *CompactionStrategy
	attempts            int
	successes           int
	failures            int
	consecutiveFailures int
	lastAttemptRecords  int
	lastReason          string
}

// NewProgressiveCompactionCoordinator creates a coordinator for one session.
func NewProgressiveCompactionCoordinator(ctx context.Context, opts CompactionCoordinatorOptions) (*ProgressiveCompactionCoordinator, error) {
	if opts.Engine == nil {
		return nil, errors.New("contextengine: progressive compaction coordinator requires an engine")
	}
	if opts.SessionID == "" {
		return nil, errors.New("contextengine: progressive compaction coordinator requires a session id")
	}
	if opts.ContextWindow <= 0 {
		return nil, errors.New("contextengine: progressive compaction coordinator requires a positive context window")
	}
	if opts.CompactAt <= 0 || opts.CompactAt > 1 {
		opts.CompactAt = 0.8
	}
	if opts.KeepRecent <= 0 {
		opts.KeepRecent = 8
	}
	if opts.RecentTurnBoundary <= 0 {
		opts.RecentTurnBoundary = opts.KeepRecent
	}
	if opts.MaxConsecutiveFailedCompactions <= 0 {
		opts.MaxConsecutiveFailedCompactions = 3
	}
	if opts.SuggestedSummaryBuilder == nil {
		opts.SuggestedSummaryBuilder = defaultSuggestedSummaryBuilder
	}
	if opts.SuggestedSummarySource == "" {
		opts.SuggestedSummarySource = "engine_hint"
	}
	if opts.EnableArchivePreservation && opts.Archive == nil {
		return nil, errors.New("contextengine: archive preservation requires a session archive")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctxC, cancel := context.WithCancel(ctx)
	return &ProgressiveCompactionCoordinator{
		ctx:       ctxC,
		cancel:    cancel,
		engine:    opts.Engine,
		sessionID: opts.SessionID,
		options:   opts,
	}, nil
}

// Close stops the coordinator and releases its lifecycle context.
func (c *ProgressiveCompactionCoordinator) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
}

// SessionID returns the session this coordinator is scoped to.
func (c *ProgressiveCompactionCoordinator) SessionID() string {
	return c.sessionID
}

// SuggestCompaction inspects the current session context and returns a
// progressive compaction strategy if one is warranted.
func (c *ProgressiveCompactionCoordinator) SuggestCompaction(now time.Time) *CompactionStrategy {
	return c.SuggestCompactionFor(now, 0, 0, "context threshold")
}

// SuggestCompactionFor inspects explicit token and record counts (falling back
// to the ContextEngine snapshot when zero) and returns a staged strategy, or
// nil when compaction is unwarranted, already in flight, or would repeat work
// on an unchanged context.
func (c *ProgressiveCompactionCoordinator) SuggestCompactionFor(now time.Time, currentTokens, recordCount int, reason string) *CompactionStrategy {
	if now.IsZero() {
		now = time.Now()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.ctx.Err() != nil {
		return nil
	}
	snapshot := c.engine.Snapshot()
	if snapshot.SessionID != "" && snapshot.SessionID != c.sessionID {
		return nil
	}
	tokens := currentTokens
	if tokens <= 0 {
		tokens = snapshot.TotalTokens
	}
	records := recordCount
	if records <= 0 {
		records = snapshot.RecordCount
		if records == 0 {
			records = len(snapshot.Records)
		}
	}
	if reason == "" {
		reason = "context threshold"
	}
	threshold := c.options.CompactAt
	if threshold <= 0 || threshold > 1 {
		threshold = 0.8
	}
	bypassThreshold := reason == "context overflow" || reason == "manual"
	if !bypassThreshold && tokens <= int(float64(c.options.ContextWindow)*threshold) {
		return nil
	}
	keep := c.options.RecentTurnBoundary
	if keep <= 0 {
		keep = c.options.KeepRecent
	}
	if keep <= 0 {
		keep = 8
	}
	if records <= keep {
		return nil
	}
	// Avoid repeated compaction on the same unchanged context. A previous
	// success sets the baseline to the post-compaction context size, so new
	// growth can trigger a later pass; a failure/no-op holds the baseline at
	// the attempted size until new records appear.
	if c.lastAttemptRecords > 0 && records <= c.lastAttemptRecords {
		return nil
	}
	if c.consecutiveFailures >= c.options.MaxConsecutiveFailedCompactions && records <= c.lastAttemptRecords {
		return nil
	}
	// A genuinely new trigger condition after repeated failures resets the
	// consecutive-failure debt so a long session can recover.
	if c.consecutiveFailures >= c.options.MaxConsecutiveFailedCompactions && records > c.lastAttemptRecords {
		c.consecutiveFailures = 0
	}
	rules := c.requiredPreservationRules()
	maxRemoved := records - keep
	if maxRemoved <= 0 {
		return nil
	}
	strategy := &CompactionStrategy{
		SessionID:   c.sessionID,
		Reason:      reason,
		Preserve:    rules,
		MaxRemoved:  maxRemoved,
		Expiry:      now.Add(c.strategyTTL()),
		recordCount: records,
	}
	hint := c.options.SuggestedSummaryBuilder(c.sessionID, c.attempts+1, rules)
	if len(hint) > maxHintChars {
		hint = hint[:maxHintChars] + "…"
	}
	strategy.SuggestedSummary = hint
	if hint != "" {
		strategy.SuggestedSummaryTokens = estimateHintTokens(hint)
		strategy.SuggestedSummarySource = c.options.SuggestedSummarySource
	}
	c.lastStrategy = strategy
	c.lastAttemptRecords = records
	c.lastReason = reason
	cloned := *strategy
	cloned.Preserve = append([]PreservationRule(nil), strategy.Preserve...)
	return &cloned
}

// modelCompactionResult is the engine's view of a real Compactor result. It is
// intentionally separate from agent.CompactionResult so this package does not
// mutate the real compaction contract.
type modelCompactionResult struct {
	// Summary is the model-facing summary text.
	Summary string
	// Context is the replacement model-facing context.
	Context []agent.Message
	// Removed is the number of original records removed from model-facing context.
	Removed int
	// PreservedArchiveRecall indicates whether original records remain available
	// through archive + recall.
	PreservedArchiveRecall bool
}

// RecordCompactionResult records the outcome of a model-facing compaction pass
// and updates the coordinator's internal state.
func (c *ProgressiveCompactionCoordinator) RecordCompactionResult(ctx context.Context, strategy *CompactionStrategy, result modelCompactionResult) error {
	if strategy == nil {
		return errors.New("contextengine: compaction result recorded without a strategy")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("contextengine: coordinator is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if strategy.SessionID != "" && strategy.SessionID != c.sessionID {
		return errors.New("contextengine: strategy belongs to another session")
	}
	if !strategy.Expiry.IsZero() && time.Now().After(strategy.Expiry) {
		c.recordCompactionEvent(strategy, result, "stale_strategy")
		return errors.New("contextengine: compaction strategy expired")
	}
	if result.Removed < 0 || result.Removed > strategy.MaxRemoved {
		c.recordCompactionEvent(strategy, result, "bounded_removal_violation")
		c.failures++
		c.consecutiveFailures++
		return fmt.Errorf("contextengine: compaction removed %d records, strategy allowed %d", result.Removed, strategy.MaxRemoved)
	}
	if c.options.EnableArchivePreservation {
		if err := c.ensureArchivePreservation(strategy, result); err != nil {
			c.recordCompactionEvent(strategy, result, "archive_preservation_failed")
			c.failures++
			c.consecutiveFailures++
			return err
		}
	}
	c.attempts++
	c.successes++
	c.consecutiveFailures = 0
	records := strategy.recordCount
	if len(result.Context) > 0 {
		records = len(result.Context)
	}
	c.lastAttemptRecords = records
	cloned := *strategy
	cloned.Preserve = append([]PreservationRule(nil), strategy.Preserve...)
	c.lastStrategy = &cloned
	c.recordCompactionEvent(strategy, result, "completed")
	return nil
}

// RecordCompactionFailure records a failed or cancelled compaction attempt and
// advances the coordinator's backoff state without mutating session context.
func (c *ProgressiveCompactionCoordinator) RecordCompactionFailure(ctx context.Context, strategy *CompactionStrategy, cause error) error {
	if strategy == nil {
		return errors.New("contextengine: compaction failure recorded without a strategy")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("contextengine: coordinator is closed")
	}
	if strategy.SessionID != "" && strategy.SessionID != c.sessionID {
		return errors.New("contextengine: strategy belongs to another session")
	}
	outcome := "failed"
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) || ctx.Err() != nil {
		outcome = "cancelled"
	}
	c.attempts++
	c.failures++
	c.consecutiveFailures++
	if strategy.recordCount > c.lastAttemptRecords {
		c.lastAttemptRecords = strategy.recordCount
	}
	result := modelCompactionResult{Removed: 0}
	c.recordCompactionEvent(strategy, result, outcome)
	return nil
}

// RecordCompactionNoop records a pass that produced no removable records. It
// advances the unchanged-context gate without counting a compaction attempt.
func (c *ProgressiveCompactionCoordinator) RecordCompactionNoop(strategy *CompactionStrategy) {
	if strategy == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if strategy.recordCount > c.lastAttemptRecords {
		c.lastAttemptRecords = strategy.recordCount
	}
}

// LastStrategy returns the most recent non-stale strategy for this session.
func (c *ProgressiveCompactionCoordinator) LastStrategy() *CompactionStrategy {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastStrategy == nil {
		return nil
	}
	if !c.lastStrategy.Expiry.IsZero() && c.lastStrategy.Expiry.Before(time.Now()) {
		return nil
	}
	cloned := *c.lastStrategy
	cloned.Preserve = append([]PreservationRule(nil), c.lastStrategy.Preserve...)
	return &cloned
}

// CompactionAttempts returns the number of recorded compaction attempts.
func (c *ProgressiveCompactionCoordinator) CompactionAttempts() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attempts
}

// CompactionSuccesses returns the number of successful compaction passes.
func (c *ProgressiveCompactionCoordinator) CompactionSuccesses() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.successes
}

// RecentTurnBoundary returns the coordinator's configured recent-turn boundary.
func (c *ProgressiveCompactionCoordinator) RecentTurnBoundary() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.options.RecentTurnBoundary
}

// ConsecutiveFailedCompactions returns the current consecutive failure count.
func (c *ProgressiveCompactionCoordinator) ConsecutiveFailedCompactions() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.consecutiveFailures
}

// ArchivedSummary returns the most recent recorded outcome summary for tests.
// It is not part of the runtime algorithm.
func (c *ProgressiveCompactionCoordinator) lastOutcome() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastStrategy == nil {
		return ""
	}
	return c.lastStrategy.Reason
}

func (c *ProgressiveCompactionCoordinator) requiredPreservationRules() []PreservationRule {
	return agent.DefaultPreservationRules()
}

func (c *ProgressiveCompactionCoordinator) strategyTTL() time.Duration {
	return 5 * time.Minute
}

const maxHintChars = 4096

func estimateHintTokens(summary string) int {
	return len(summary) / 4
}

func (c *ProgressiveCompactionCoordinator) ensureArchivePreservation(strategy *CompactionStrategy, result modelCompactionResult) error {
	for _, rule := range strategy.Preserve {
		if rule.Category == PreserveArchiveRecall && rule.Required && !result.PreservedArchiveRecall {
			return errors.New("contextengine: progressive compaction cannot replace model-facing context when archive recall is not preserved")
		}
	}
	return nil
}

func (c *ProgressiveCompactionCoordinator) recordCompactionEvent(strategy *CompactionStrategy, result modelCompactionResult, outcome string) {
	summary := c.compactionSummary(strategy, result, outcome)
	_ = c.engine.RecordCompaction(summary, result.Removed, c.sessionID)
	if c.options.Archive != nil && !c.options.Archive.IsDisabled() {
		_, _ = c.options.Archive.AddCompaction(summary, result.Removed, "")
	}
}

func (c *ProgressiveCompactionCoordinator) compactionSummary(strategy *CompactionStrategy, result modelCompactionResult, outcome string) string {
	summary := fmt.Sprintf("progressive_compaction outcome=%s reason=%s removed=%d preserved=%d attempt=%d",
		outcome, strategy.Reason, result.Removed, len(strategy.Preserve), c.attempts+1)
	if strategy.SuggestedSummary != "" {
		summary += "\nengine_hint:\n" + strategy.SuggestedSummary
	}
	return summary
}

// defaultSuggestedSummaryBuilder builds a deterministic, bounded hint for
// model-facing compaction. It must not call providers and must not invent facts.
func defaultSuggestedSummaryBuilder(sessionID string, attempt int, preserve []PreservationRule) string {
	categories := make([]string, 0, len(preserve))
	for _, rule := range preserve {
		categories = append(categories, rule.Category)
	}
	return fmt.Sprintf(
		"[progressive context hint, session=%s, attempt=%d]\n"+
			"Keep: %s\n"+
			"Do not invent new requirements or outcomes.\n"+
			"Preserve unresolved errors, tool-call pairings and recent turns.",
		sessionID, attempt, strings.Join(categories, ", "),
	)
}

// compactionRecorder records progressive compaction events through the session
// ContextEngine and the session archive.
type compactionRecorder struct {
	engine    ContextEngine
	sessionID string
	archive   *archive.ArchiveSession
}

func newCompactionRecorder(engine ContextEngine, sessionID string, archiveSession *archive.ArchiveSession) *compactionRecorder {
	return &compactionRecorder{engine: engine, sessionID: sessionID, archive: archiveSession}
}

func (r *compactionRecorder) Record(strategy *CompactionStrategy, result modelCompactionResult, outcome string) {
	if r == nil || strategy == nil {
		return
	}
	summary := fmt.Sprintf("progressive_compaction outcome=%s reason=%s removed=%d preserved=%d",
		outcome, strategy.Reason, result.Removed, len(strategy.Preserve))
	if strategy.SuggestedSummary != "" {
		summary += "\nengine_hint:\n" + strategy.SuggestedSummary
	}
	if r.engine != nil {
		_ = r.engine.RecordCompaction(summary, result.Removed, r.sessionID)
	}
	if r.archive != nil && !r.archive.IsDisabled() {
		_, _ = r.archive.AddCompaction(summary, result.Removed, "")
	}
}

// CoordinatedCompactor wraps a real Compactor with a session coordinator so
// every production compaction pass is bounded, de-duplicated across unchanged
// contexts and gated on archive preservation before model-facing replacement.
type CoordinatedCompactor struct {
	Inner       agent.Compactor
	Coordinator *ProgressiveCompactionCoordinator
}

// NewCoordinatedCompactor builds a production compactor wrapper for one session.
func NewCoordinatedCompactor(inner agent.Compactor, opts CompactionCoordinatorOptions) (*CoordinatedCompactor, error) {
	if inner == nil {
		return nil, errors.New("contextengine: coordinated compactor requires an inner compactor")
	}
	coordinator, err := NewProgressiveCompactionCoordinator(context.Background(), opts)
	if err != nil {
		return nil, err
	}
	return &CoordinatedCompactor{Inner: inner, Coordinator: coordinator}, nil
}

// Close stops the coordinator lifecycle.
func (c *CoordinatedCompactor) Close() {
	if c != nil && c.Coordinator != nil {
		c.Coordinator.Close()
	}
}

// Compact bounds the wrapped compactor and records the outcome.
func (c *CoordinatedCompactor) Compact(ctx context.Context, request agent.CompactionRequest) (agent.CompactionResult, error) {
	if c == nil || c.Inner == nil {
		return agent.CompactionResult{}, errors.New("contextengine: compactor is not configured")
	}
	if err := ctx.Err(); err != nil {
		return agent.CompactionResult{}, err
	}
	if c.Coordinator == nil {
		return c.Inner.Compact(ctx, request)
	}
	tokens := request.CurrentTokens
	if tokens <= 0 {
		tokens = estimateCompactionTokens(request.Messages)
	}
	reason := request.Reason
	if reason == "" {
		reason = "context threshold"
	}
	strategy := c.Coordinator.SuggestCompactionFor(time.Now(), tokens, len(request.Messages), reason)
	if strategy == nil {
		return agent.CompactionResult{Context: cloneAgentMessages(request.Messages)}, nil
	}
	if request.MaxRemoved <= 0 || request.MaxRemoved > strategy.MaxRemoved {
		request.MaxRemoved = strategy.MaxRemoved
	}
	if len(request.Preserve) == 0 {
		request.Preserve = append([]agent.PreservationRule(nil), strategy.Preserve...)
	}
	result, err := c.Inner.Compact(ctx, request)
	if err != nil {
		_ = c.Coordinator.RecordCompactionFailure(ctx, strategy, err)
		return agent.CompactionResult{}, err
	}
	if err := ctx.Err(); err != nil {
		_ = c.Coordinator.RecordCompactionFailure(ctx, strategy, err)
		return agent.CompactionResult{}, err
	}
	if result.Removed <= 0 || len(result.Context) == 0 {
		c.Coordinator.RecordCompactionNoop(strategy)
		return result, nil
	}
	preserved := false
	if c.Coordinator.options.EnableArchivePreservation {
		archiveSession := c.Coordinator.options.Archive
		if archiveSession == nil {
			err := errors.New("contextengine: progressive compaction requires archive preservation")
			_ = c.Coordinator.RecordCompactionFailure(ctx, strategy, err)
			return agent.CompactionResult{}, err
		}
		removed := diffMessages(request.Messages, result.Context)
		if err := archiveSession.PreserveCompactionOriginals(ctx, removed); err != nil {
			_ = c.Coordinator.RecordCompactionFailure(ctx, strategy, err)
			return agent.CompactionResult{}, fmt.Errorf("contextengine: preserve original records: %w", err)
		}
		preserved = true
	}
	modelResult := modelCompactionResult{
		Summary:                result.Summary,
		Context:                result.Context,
		Removed:                result.Removed,
		PreservedArchiveRecall: preserved,
	}
	if err := c.Coordinator.RecordCompactionResult(ctx, strategy, modelResult); err != nil {
		return agent.CompactionResult{}, err
	}
	return result, nil
}

func estimateCompactionTokens(messages []agent.Message) int {
	total := 0
	for _, message := range messages {
		total += len(message.Content)/4 + 4
		for _, call := range message.ToolCalls {
			total += len(call.Name)/4 + len(call.Arguments)/4 + 4
		}
	}
	return total
}

func cloneAgentMessages(messages []agent.Message) []agent.Message {
	out := make([]agent.Message, len(messages))
	copy(out, messages)
	for i := range out {
		if out[i].ToolCalls != nil {
			out[i].ToolCalls = append([]agent.ToolCall(nil), out[i].ToolCalls...)
		}
	}
	return out
}

func diffMessages(original, kept []agent.Message) []agent.Message {
	remaining := make(map[string]int, len(kept))
	for _, message := range kept {
		remaining[messageKey(message)]++
	}
	var removed []agent.Message
	for _, message := range original {
		key := messageKey(message)
		if remaining[key] > 0 {
			remaining[key]--
			continue
		}
		removed = append(removed, message)
	}
	return removed
}

func messageKey(message agent.Message) string {
	var b strings.Builder
	b.WriteString(message.Role)
	b.WriteString("\x00")
	b.WriteString(message.Content)
	b.WriteString("\x00")
	b.WriteString(message.ToolCallID)
	for _, call := range message.ToolCalls {
		b.WriteString("\x00")
		b.WriteString(call.ID)
		b.WriteString("\x00")
		b.WriteString(call.Name)
		b.WriteString("\x00")
		b.Write(call.Arguments)
	}
	return b.String()
}
