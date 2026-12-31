package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/goal"
	"github.com/featheragent/featheragent/internal/interaction"
	"net/url"
	"os"
	"regexp"
	"strings"
)

var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(authorization\s*[:=]\s*(?:(?:bearer|basic)\s+)?)[^\s,;"']+`),
	regexp.MustCompile(`(?i)(api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|password|passwd|secret)(\s*[=:]\s*|\s+)[^\s,;"']+`),
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`),
	regexp.MustCompile(`(?i)(token\s*[=:]\s*)[A-Za-z0-9._~+/=-]+`),
}

// redactor collects known configured credential values. It is used only when
// constructing client-facing copies; it never changes requests, runtime state,
// persisted records, or broker responses.
type redactor struct{ values []string }

func newRedactor(values ...string) redactor {
	r := redactor{}
	seen := map[string]bool{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) >= 4 && !seen[v] {
			seen[v] = true
			r.values = append(r.values, v)
		}
	}
	return r
}
func redactText(text string, r redactor) string {
	for _, v := range r.values {
		text = strings.ReplaceAll(text, v, "[REDACTED]")
	}
	if !mayContainCredentialLabel(text) {
		return text
	}
	for _, p := range credentialPatterns {
		text = p.ReplaceAllString(text, "$1[REDACTED]")
	}
	return text
}

// Skip regex scanning only when credential labels cannot be present.
// Preserve Unicode case-folding behavior by scanning non-ASCII text normally.
func mayContainCredentialLabel(text string) bool {
	if strings.IndexFunc(text, func(r rune) bool {
		return r > 127
	}) >= 0 {
		return true
	}
	lower := strings.ToLower(text)
	for _, label := range []string{
		"authorization", "api", "access", "refresh",
		"client", "password", "passwd", "secret",
		"bearer", "token",
	} {
		if strings.Contains(lower, label) {
			return true
		}
	}
	return false
}

func redactorForRuntimeConfig(dir string) redactor {
	cfg, err := configLoad(dir)
	if err != nil {
		return newRedactor()
	}
	var values []string
	for name := range cfg.Providers {
		if secret, err := cfg.Credential(name); err == nil {
			values = append(values, secret)
		}
	}
	for _, integration := range cfg.MCP {
		for _, v := range integration.Env {
			if strings.HasPrefix(v, "env:") {
				if secret := os.Getenv(strings.TrimPrefix(v, "env:")); secret != "" {
					values = append(values, secret)
				}
			}
		}
		for _, v := range integration.Headers {
			if strings.HasPrefix(v, "env:") {
				if secret := os.Getenv(strings.TrimPrefix(v, "env:")); secret != "" {
					values = append(values, secret)
				}
			}
		}
	}
	return newRedactor(values...)
}

// configLoad is a small seam for centralized credential discovery.
var configLoad = func(dir string) (config.Config, error) { return config.Load(dir) }

func redactEvent(ev agent.Event, r redactor) agent.Event {
	ev.Text = redactText(ev.Text, r)
	ev.Output = redactText(ev.Output, r)
	ev.Activity = redactText(ev.Activity, r)
	if ev.Err != nil {
		ev.Err = clientRedactedError(ev.Err, r)
	}
	if ev.Call != nil {
		c := *ev.Call
		c.Name = redactText(c.Name, r)
		c.Arguments = json.RawMessage(redactJSON(c.Arguments, r))
		ev.Call = &c
	}
	for i := range ev.Calls {
		ev.Calls[i].Name = redactText(ev.Calls[i].Name, r)
		ev.Calls[i].Arguments = json.RawMessage(redactJSON(ev.Calls[i].Arguments, r))
	}
	if len(ev.Data) > 0 {
		ev.Data = json.RawMessage(redactJSON(ev.Data, r))
	}
	ev.Messages = redactMessages(ev.Messages, r)
	return ev
}

type redactedError struct {
	message string
	cause   error
}

func (e redactedError) Error() string { return e.message }
func (e redactedError) Unwrap() error { return e.cause }
func clientRedactedError(err error, r redactor) error {
	cause := error(nil)
	if errors.Is(err, context.Canceled) {
		cause = context.Canceled
	} else if errors.Is(err, context.DeadlineExceeded) {
		cause = context.DeadlineExceeded
	}
	return redactedError{message: redactText(err.Error(), r), cause: cause}
}
func redactJSON(raw []byte, r redactor) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return []byte(redactText(string(raw), r))
	}
	walkRedacted(&v, r)
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("[REDACTED]")
	}
	return b
}

// redactArguments applies secret-text and structured-JSON redaction to an
// interaction argument string. It returns the input byte-for-byte unchanged
// when no configured secret, credential pattern, or sensitive JSON field is
// present so ordinary approval details retain their original formatting.
func redactArguments(arguments string, r redactor) string {
	if arguments == "" {
		return arguments
	}
	var v any
	if json.Unmarshal([]byte(arguments), &v) != nil {
		return redactText(arguments, r)
	}
	if !walkRedacted(&v, r) {
		return arguments
	}
	b, err := json.Marshal(v)
	if err != nil {
		return redactText(arguments, r)
	}
	return string(b)
}

// walkRedacted reports whether any value changed.
func walkRedacted(v *any, r redactor) bool {
	changed := false
	switch x := (*v).(type) {
	case string:
		redacted := redactText(x, r)
		if redacted != x {
			*v = redacted
			changed = true
		}
	case []any:
		for i := range x {
			if walkRedacted(&x[i], r) {
				changed = true
			}
		}
	case map[string]any:
		for k, val := range x {
			if sensitiveKey(k) {
				if s, ok := val.(string); !ok || s != "[REDACTED]" {
					x[k] = "[REDACTED]"
					changed = true
				}
			} else {
				if walkRedacted(&val, r) {
					changed = true
				}
				x[k] = val
			}
		}
	}
	return changed
}
func sensitiveKey(k string) bool {
	k = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(k, "-", "_"), " ", "_"))
	for _, s := range []string{"authorization", "api_key", "apikey", "access_token", "refresh_token", "client_secret", "password", "passwd", "secret", "credential", "token"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}
func redactURL(text string, r redactor) string {
	u, err := url.Parse(text)
	if err != nil {
		return redactText(text, r)
	}
	if u.User != nil {
		u.User = url.UserPassword("[REDACTED]", "[REDACTED]")
	}
	return redactText(u.String(), r)
}

func redactMessages(in []agent.Message, r redactor) []agent.Message {
	out := append([]agent.Message(nil), in...)
	for i := range out {
		out[i].Content = redactText(out[i].Content, r)
		// ToolCalls and RawMessage arguments are nested slices. Clone the call
		// slice before replacing arguments so redaction never writes through to
		// a shared runtime event or persisted history value.
		if len(in[i].ToolCalls) > 0 {
			out[i].ToolCalls = append([]agent.ToolCall(nil), in[i].ToolCalls...)
			for j := range out[i].ToolCalls {
				out[i].ToolCalls[j].Arguments = json.RawMessage(redactJSON(in[i].ToolCalls[j].Arguments, r))
			}
		}
	}
	return out
}
func redactInteraction(i Interaction, r redactor) Interaction {
	i.ToolName = redactText(i.ToolName, r)
	i.Reason = redactText(i.Reason, r)
	i.Arguments = redactArguments(i.Arguments, r)
	if len(i.Questions) > 0 {
		// Clone the question and choice slices so redaction does not write into
		// pending interactions that may be read concurrently by other callers.
		questions := append([]interaction.Question(nil), i.Questions...)
		for n := range questions {
			questions[n].Question = redactText(questions[n].Question, r)
			questions[n].Recommendation = redactText(questions[n].Recommendation, r)
			if len(questions[n].Choices) > 0 {
				choices := append([]string(nil), questions[n].Choices...)
				for k := range choices {
					choices[k] = redactText(choices[k], r)
				}
				questions[n].Choices = choices
			}
		}
		i.Questions = questions
	}
	return i
}
func redactGatewayEvent(e Event, r redactor) Event {
	e.Event = redactEvent(e.Event, r)
	if e.Goal != nil {
		g := *e.Goal
		g.Goal = redactGoalView(g.Goal, r)
		g.Report = redactText(g.Report, r)
		g.Error = redactText(g.Error, r)
		g.Notice = redactText(g.Notice, r)
		if g.Verdict != nil {
			v := *g.Verdict
			v.Feedback = redactText(v.Feedback, r)
			g.Verdict = &v
		}
		e.Goal = &g
	}
	if e.Queue != nil {
		q := *e.Queue
		q.State.Messages = append([]QueuedMessage(nil), e.Queue.State.Messages...)
		for i := range q.State.Messages {
			q.State.Messages[i].Text = redactText(q.State.Messages[i].Text, r)
		}
		e.Queue = &q
	}
	return e
}
func redactSubagentView(s SubagentView, r redactor) SubagentView {
	s.Task = redactText(s.Task, r)
	s.Result = redactText(s.Result, r)
	for i := range s.History {
		s.History[i] = redactEvent(s.History[i], r)
	}
	for i := range s.Reasoning {
		s.Reasoning[i] = redactEvent(s.Reasoning[i], r)
	}
	return s
}
func redactConfig(c *ConfigView, r redactor) *ConfigView {
	out := *c
	out.Providers = cloneConfigProviders(c.Providers)
	out.Layer.Providers = cloneConfigProviders(c.Layer.Providers)
	for n, p := range out.Layer.Providers {
		p.BaseURL = redactText(p.BaseURL, r)
		p.APIKeyEnv = redactText(p.APIKeyEnv, r)
		out.Layer.Providers[n] = p
	}
	out.Layer.MCP = cloneConfigIntegrations(c.Layer.MCP)
	for n, i := range out.Layer.MCP {
		i.URL = redactURL(i.URL, r)
		for k, v := range i.Headers {
			i.Headers[k] = redactText(v, r)
		}
		for k, v := range i.Env {
			i.Env[k] = redactText(v, r)
		}
		for k, v := range i.Args {
			i.Args[k] = redactText(v, r)
		}
		out.Layer.MCP[n] = i
	}
	for n, p := range out.Providers {
		p.BaseURL = redactText(p.BaseURL, r)
		p.APIKeyEnv = redactText(p.APIKeyEnv, r)
		out.Providers[n] = p
	}
	out.MCP = cloneConfigIntegrations(c.MCP)
	for n, i := range out.MCP {
		i.URL = redactURL(i.URL, r)
		for k, v := range i.Headers {
			i.Headers[k] = redactText(v, r)
		}
		for k, v := range i.Env {
			i.Env[k] = redactText(v, r)
		}
		for k, v := range i.Args {
			i.Args[k] = redactText(v, r)
		}
		out.MCP[n] = i
	}
	return &out
}
func cloneConfigProviders(in map[string]config.Provider) map[string]config.Provider {
	out := make(map[string]config.Provider, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
func cloneConfigIntegrations(in map[string]config.Integration) map[string]config.Integration {
	out := make(map[string]config.Integration, len(in))
	for k, v := range in {
		v.Args = append([]string(nil), v.Args...)
		v.Env = cloneStringMap(v.Env)
		v.Headers = cloneStringMap(v.Headers)
		out[k] = v
	}
	return out
}
func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// ClientRedactor returns a detached redaction capability for client adapters.
// The private values are never exposed; applying it only changes caller-owned copies.
type ClientRedactor struct{ r redactor }

func (g *Gateway) ClientRedactor(session string) ClientRedactor {
	g.mu.Lock()
	e := g.sessions[session]
	g.mu.Unlock()
	if e == nil {
		return ClientRedactor{}
	}
	return ClientRedactor{r: e.redact}
}
func (r ClientRedactor) Text(s string) string                 { return redactText(s, r.r) }
func (r ClientRedactor) Arguments(raw json.RawMessage) string { return string(redactJSON(raw, r.r)) }

func redactGoalView(g GoalView, r redactor) GoalView {
	g.CompletedAt = cloneTimePointer(g.CompletedAt)
	g.Objective = redactText(g.Objective, r)
	g.EffectiveObjective = redactText(g.EffectiveObjective, r)
	g.LastReport = redactText(g.LastReport, r)
	g.Feedback = redactText(g.Feedback, r)
	g.PausedReason = redactText(g.PausedReason, r)
	g.Notice = redactText(g.Notice, r)
	g.Amendments = append([]goal.Amendment(nil), g.Amendments...)
	for i := range g.Amendments {
		g.Amendments[i].Text = redactText(g.Amendments[i].Text, r)
	}
	g.Judging = append([]goal.JudgeRecord(nil), g.Judging...)
	for i := range g.Judging {
		g.Judging[i].Report = redactText(g.Judging[i].Report, r)
		g.Judging[i].Error = redactText(g.Judging[i].Error, r)
		if g.Judging[i].Verdict != nil {
			v := *g.Judging[i].Verdict
			v.Feedback = redactText(v.Feedback, r)
			g.Judging[i].Verdict = &v
		}
	}
	return g
}
