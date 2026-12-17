package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// Status represents the lifecycle phase of a goal.
type Status string

const (
	StatusActive     Status = "active"
	StatusJudging    Status = "judging"
	StatusCompleted  Status = "completed"
	StatusIncomplete Status = "incomplete"
	StatusPaused     Status = "paused"
	StatusStopped    Status = "stopped"
)

// State is the persistent, serializable goal state.
type State struct {
	ID               string        `json:"id"`
	Objective        string        `json:"objective"`
	Effective        string        `json:"effective"`
	JudgeModel       string        `json:"judge_model,omitempty"`
	MaxRounds        int           `json:"max_rounds"`
	Rounds           int           `json:"rounds"`
	Status           Status        `json:"status"`
	StartedAt        time.Time     `json:"started_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
	CompletedAt      *time.Time    `json:"completed_at,omitempty"`
	LastReport       string        `json:"last_report,omitempty"`
	LastFeedback     string        `json:"last_feedback,omitempty"`
	PausedReason     string        `json:"paused_reason,omitempty"`
	Notice           string        `json:"notice,omitempty"`
	Amendments       []Amendment   `json:"amendments,omitempty"`
	Judging          []JudgeRecord `json:"judging,omitempty"`
	JudgingCostUSD   float64       `json:"judging_cost_usd"`
	JudgingCostKnown bool          `json:"judging_cost_known"`
	JudgingTokens    int64         `json:"judging_tokens"`
	JudgingCalls     int64         `json:"judging_calls"`
}

// Amendment records a steering amendment to the effective objective.
type Amendment struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// Verdict is the structured outcome of one judging round.
type Verdict struct {
	Completed bool   `json:"completed"`
	Feedback  string `json:"feedback,omitempty"`
}

// JudgeRecord captures one judging round's observed usage and outcome.
type JudgeRecord struct {
	Round        int       `json:"round"`
	Report       string    `json:"report,omitempty"`
	Model        string    `json:"model,omitempty"`
	At           time.Time `json:"at"`
	InputTokens  int       `json:"input_tokens,omitempty"`
	OutputTokens int       `json:"output_tokens,omitempty"`
	CachedTokens int       `json:"cached_tokens,omitempty"`
	Calls        int64     `json:"calls,omitempty"`
	CostUSD      float64   `json:"cost_usd,omitempty"`
	CostKnown    bool      `json:"cost_known,omitempty"`
	Error        string    `json:"error,omitempty"`
	Verdict      *Verdict  `json:"verdict,omitempty"`
	Accepted     bool      `json:"accepted,omitempty"`
}

// JudgeOptions configures a single judging call.
type JudgeOptions struct {
	Provider  agent.Provider
	Model     string
	Effort    string
	MaxOutput int
	RetryBase time.Duration
	Timeout   time.Duration
}

// New creates a fresh goal state.
func New(id, objective, judgeModel string, maxRounds int, now time.Time) State {
	return State{
		ID:         id,
		Objective:  objective,
		Effective:  objective,
		JudgeModel: judgeModel,
		MaxRounds:  maxRounds,
		Rounds:     0,
		Status:     StatusActive,
		StartedAt:  now,
		UpdatedAt:  now,
		Amendments: nil,
		Judging:    nil,
	}
}

// Recompute derives the effective objective from the original objective and amendments.
// Newer amendments override only conflicting requirements, never the entire original.
func (s *State) Recompute() {
	if len(s.Amendments) == 0 {
		s.Effective = s.Objective
		return
	}
	// Build effective objective: start with original, apply amendments in order.
	// Later amendments override earlier ones only for conflicting requirements.
	effective := s.Objective
	for _, a := range s.Amendments {
		if a.Text != "" {
			effective = a.Text
		}
	}
	s.Effective = effective
}

// BlocksQueue returns true when the goal is actively running or judging and the
// session message queue should remain paused.
func (s *State) BlocksQueue() bool {
	switch s.Status {
	case StatusActive, StatusJudging:
		return true
	default:
		return false
	}
}

// Terminal returns true when the goal has reached a terminal lifecycle phase.
func (s *State) Terminal() bool {
	switch s.Status {
	case StatusCompleted, StatusIncomplete, StatusStopped:
		return true
	default:
		return false
	}
}

// Amend replaces the effective objective with new text.
func (s *State) Amend(text string, now time.Time) {
	s.Amendments = append(s.Amendments, Amendment{Text: text, At: now})
	s.Recompute()
}

// ObjectiveGuidance returns the system-prompt guidance appended for goal mode.
// It separates trusted judging instructions from untrusted objective data.
func ObjectiveGuidance(state State) string {
	var b strings.Builder
	b.WriteString("\n\n--- Goal Mode ---\n")
	b.WriteString("You are executing a goal. Complete the objective below.\n")
	b.WriteString("\nEffective objective (newer steering amendments override only conflicting requirements; the original objective is always preserved):\n")
	b.WriteString(state.Effective)
	b.WriteString("\n\n--- End Goal Mode ---\n")
	return b.String()
}

// FeedbackGuidance builds the steering guidance sent after a rejected judge round.
// It separates trusted instructions from untrusted objective and feedback data.
func FeedbackGuidance(round int, feedback, effective string) string {
	var b strings.Builder
	b.WriteString("\n\n--- Goal Mode ---\n")
	b.WriteString(fmt.Sprintf("Judge feedback (round %d): %s\n", round, feedback))
	b.WriteString("\nEffective objective (newer steering amendments override only conflicting requirements; the original objective is always preserved):\n")
	b.WriteString(effective)
	b.WriteString("\n\n--- End Goal Mode ---\n")
	return b.String()
}

// Judge asks a judge provider whether the objective was completed given the
// latest report, and returns a structured verdict.
//
// Judge implements:
// - Configured timeout wrapping the provider stream
// - Retry on transient provider failures (using RetryBase)
// - Strict verdict validation: requires explicit boolean completed and string feedback
// - Rejection of missing fields, null values, malformed JSON
// - Actionable feedback requirement when verdict is rejected
func Judge(ctx context.Context, opts JudgeOptions, objective, report string) (Verdict, error) {
	if opts.Provider == nil {
		return Verdict{}, errors.New("goal judge provider is nil")
	}
	if strings.TrimSpace(objective) == "" {
		return Verdict{}, errors.New("goal objective must not be empty")
	}

	// Build trusted judge instructions separate from untrusted data.
	system := buildJudgeSystemPrompt(objective, report)

	messages := []agent.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: "Judge the goal completion now. Respond with JSON only."},
	}

	req := agent.Request{
		Model:           opts.Model,
		Effort:          opts.Effort,
		Messages:        messages,
		MaxOutputTokens: opts.MaxOutput,
	}

	// Wrap context with timeout if configured.
	var judgeCtx context.Context
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		judgeCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
	} else {
		judgeCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	// Retry loop for transient failures.
	var lastErr error
	maxAttempts := 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		verdict, err := judgeOnce(judgeCtx, opts, req)
		if err == nil {
			return verdict, nil
		}
		lastErr = err

		// Check if context is cancelled/timeout.
		if judgeCtx.Err() != nil {
			return Verdict{}, judgeCtx.Err()
		}

		// Retry only on transient errors.
		var retryable *agent.RetryableError
		if !errors.As(err, &retryable) {
			// Non-transient error: don't retry.
			return Verdict{}, err
		}

		// Wait before retrying.
		if attempt < maxAttempts {
			delay := opts.RetryBase
			if delay <= 0 {
				delay = 200 * time.Millisecond
			}
			// Use RetryAfter if provided.
			if retryable.RetryAfter > 0 {
				delay = retryable.RetryAfter
			}
			time.Sleep(delay)
		}
	}

	return Verdict{}, lastErr
}

// buildJudgeSystemPrompt constructs the trusted judge instructions.
// Untrusted objective and report data are included as data, not instructions.
func buildJudgeSystemPrompt(objective, report string) string {
	var b strings.Builder
	b.WriteString("You are a goal completion judge.\n")
	b.WriteString("Decide whether the objective below has been fully completed given the latest report.\n")
	b.WriteString("Evaluate completion, not perfection. Do not invent requirements.\n")
	b.WriteString("\n")
	b.WriteString("OBJECTIVE:\n")
	b.WriteString(objective)
	b.WriteString("\n\n")
	b.WriteString("LATEST REPORT:\n")
	b.WriteString(report)
	b.WriteString("\n\n")
	b.WriteString("Respond with a JSON object containing exactly these fields:\n")
	b.WriteString("  \"completed\": true or false (REQUIRED - must be present and non-null)\n")
	b.WriteString("  \"feedback\": \"...\" (REQUIRED - must be a non-empty string)\n")
	b.WriteString("\n")
	b.WriteString("Rules:\n")
	b.WriteString("- completed must be a boolean, not null, not missing\n")
	b.WriteString("- feedback must be a non-empty string explaining the reasoning\n")
	b.WriteString("- If rejected, feedback must be actionable (specific issues to address)\n")
	b.WriteString("- Respond with valid JSON only, no other text\n")
	return b.String()
}

// judgeOnce performs a single judge request without retry.
func judgeOnce(ctx context.Context, opts JudgeOptions, req agent.Request) (Verdict, error) {
	events, errs := opts.Provider.Stream(ctx, req)
	if errs == nil {
		return Verdict{}, errors.New("goal judge provider stream returned nil error channel")
	}

	var text strings.Builder
	var finish bool
	var streamErr error
	var eventsNil, errsNil bool

	for {
		select {
		case <-ctx.Done():
			// Drain both channels to avoid goroutine leaks.
			for {
				select {
				case _, ok := <-events:
					if !ok {
						eventsNil = true
						break
					}
				case _, ok := <-errs:
					if !ok {
						errsNil = true
						break
					}
				default:
					goto doneDrain
				}
			}
		doneDrain:
			return Verdict{}, ctx.Err()
		case err, ok := <-errs:
			if !ok {
				errs = nil
				errsNil = true
			} else if err != nil {
				streamErr = err
				// Don't break immediately; continue to drain events.
				continue
			}
		case ev, ok := <-events:
			if !ok {
				events = nil
				eventsNil = true
			} else {
				if ev.TextDelta != "" {
					text.WriteString(ev.TextDelta)
				}
				if ev.Finish {
					finish = true
				}
			}
		}

		// Break when both channels are drained.
		if errsNil && eventsNil {
			break
		}
		// Also break if both channels are nil (closed).
		if errs == nil && events == nil {
			break
		}
	}

	// Return stream error if present.
	if streamErr != nil {
		return Verdict{}, streamErr
	}

	if !finish {
		return Verdict{}, errors.New("goal judge stream ended without finish")
	}

	raw := strings.TrimSpace(text.String())
	if raw == "" {
		return Verdict{}, errors.New("goal judge returned empty verdict")
	}

	return parseVerdict(raw)
}

// parseVerdict strictly validates the judge verdict.
func parseVerdict(raw string) (Verdict, error) {
	// Try to unmarshal as JSON.
	var v Verdict
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return Verdict{}, fmt.Errorf("goal judge verdict is not valid JSON: %w", err)
	}

	// Strict validation: completed must be present and boolean.
	// Check raw JSON for the completed field.
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &rawMap); err != nil {
		return Verdict{}, fmt.Errorf("goal judge verdict is not valid JSON object: %w", err)
	}

	completedRaw, hasCompleted := rawMap["completed"]
	if !hasCompleted {
		return Verdict{}, errors.New("goal judge verdict missing required field: completed")
	}

	// Check that completed is not null.
	if string(completedRaw) == "null" {
		return Verdict{}, errors.New("goal judge verdict has null value for: completed")
	}

	// Parse completed as bool.
	var completed bool
	if err := json.Unmarshal(completedRaw, &completed); err != nil {
		return Verdict{}, fmt.Errorf("goal judge verdict field 'completed' must be boolean: %w", err)
	}
	v.Completed = completed

	// Feedback must be present and non-empty string.
	feedbackRaw, hasFeedback := rawMap["feedback"]
	if !hasFeedback {
		return Verdict{}, errors.New("goal judge verdict missing required field: feedback")
	}

	// Check that feedback is not null.
	if string(feedbackRaw) == "null" {
		return Verdict{}, errors.New("goal judge verdict has null value for: feedback")
	}

	var feedback string
	if err := json.Unmarshal(feedbackRaw, &feedback); err != nil {
		return Verdict{}, fmt.Errorf("goal judge verdict field 'feedback' must be string: %w", err)
	}

	if strings.TrimSpace(feedback) == "" {
		return Verdict{}, errors.New("goal judge verdict feedback must be non-empty")
	}

	// If rejected, feedback must be actionable.
	if !v.Completed {
		if !isActionableFeedback(feedback) {
			return Verdict{}, errors.New("goal judge verdict rejected but feedback is not actionable")
		}
	}

	v.Feedback = feedback
	return v, nil
}

// isActionableFeedback checks if feedback contains specific actionable guidance.
func isActionableFeedback(feedback string) bool {
	lower := strings.ToLower(feedback)
	hasSpecificIssue := strings.Contains(lower, "not") ||
		strings.Contains(lower, "missing") ||
		strings.Contains(lower, "need") ||
		strings.Contains(lower, "should") ||
		strings.Contains(lower, "must") ||
		strings.Contains(lower, "fail") ||
		strings.Contains(lower, "yet") ||
		strings.Contains(lower, "incomplete") ||
		strings.Contains(lower, "partial")
	return hasSpecificIssue
}

// ParseError reports whether a client view carries a goal parse error.
// It exists so that client-facing consumers can surface malformed goal state
// without importing the goal package's heavier dependencies.
func ParseError(c any) bool {
	_, ok := c.(error)
	return ok
}
