package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/skills"
)

// Skill is the client-safe metadata for an available Agent Skill. Filesystem
// paths and internal discovery details are intentionally omitted.
type Skill struct {
	Name, Description, Scope string
}

type SkillContent struct {
	Skill   Skill
	Content string
}

func skillDTO(s skills.Skill) Skill {
	return Skill{Name: s.Name, Description: s.Description, Scope: s.Scope}
}

// ListSkills returns skills discovered by the session's existing manager,
// preserving its project-over-global-over-bundled precedence.
func (g *Gateway) ListSkills(session string) ([]Skill, error) {
	runtime, err := g.Get(session)
	if err != nil {
		return nil, err
	}
	if runtime.Skills == nil {
		return nil, errors.New("skills are unavailable")
	}
	items, err := runtime.Skills.List()
	if err != nil {
		return nil, err
	}
	out := make([]Skill, len(items))
	redactor := g.ClientRedactor(session)
	for i, item := range items {
		out[i] = skillDTO(item)
		out[i].Description = redactor.Text(out[i].Description)
	}
	return out, nil
}

// ReadSkill loads a skill/reference using the existing manager's path and
// symlink validation and redacts only the client-facing copy.
func (g *Gateway) ReadSkill(session, name, file string) (SkillContent, error) {
	runtime, err := g.Get(session)
	if err != nil {
		return SkillContent{}, err
	}
	if runtime.Skills == nil {
		return SkillContent{}, errors.New("skills are unavailable")
	}
	meta, content, err := runtime.Skills.Read(name, file)
	if err != nil {
		return SkillContent{}, err
	}
	redactor := g.ClientRedactor(session)
	return SkillContent{Skill: Skill{Name: meta.Name, Description: redactor.Text(meta.Description), Scope: meta.Scope}, Content: redactor.Text(content)}, nil
}

// InvokeSkill uses the same prompt and normal gateway turn/queue admission as
// TUI slash-skill invocation. Skill instructions become ordinary user input;
// persistent skill mutation still requires the runtime permission broker.
// If a turn is already running, the invocation is accepted into the session
// FIFO and the queue event stream is the admission notification; the returned
// handle then has nil channels.
func (g *Gateway) InvokeSkill(ctx context.Context, session, name, request string) (Handle, error) {
	if err := ctx.Err(); err != nil {
		return Handle{}, err
	}
	runtime, err := g.Get(session)
	if err != nil {
		return Handle{}, err
	}
	if runtime.Skills == nil {
		return Handle{}, errors.New("skills are unavailable")
	}
	meta, content, err := runtime.Skills.Read(name, skills.SkillFile)
	if err != nil {
		return Handle{}, err
	}
	prompt := fmt.Sprintf("Apply the installed Agent Skill %q.\n\nSkill instructions:\n%s", meta.Name, content)
	if strings.TrimSpace(request) != "" {
		prompt += "\n\nUser request:\n" + strings.TrimSpace(request)
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return Handle{}, ErrClosed
	}
	e := g.sessions[session]
	if e == nil {
		g.mu.Unlock()
		return Handle{}, ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	if e.closing || e.closed {
		e.mu.Unlock()
		return Handle{}, ErrClosed
	}
	if e.permissionsRestartRequired {
		e.mu.Unlock()
		return Handle{}, ErrPermissionRestartRequired
	}
	if goalBlocksQueue(e) && e.active == nil {
		e.mu.Unlock()
		return Handle{}, ErrBusy
	}
	if e.active != nil {
		// Preserve the TUI behavior of accepting an invocation while a turn runs.
		msg := e.queue.Enqueue(prompt)
		g.publishQueueLocked(e, "accepted", msg.ID, "")
		e.mu.Unlock()
		return Handle{}, nil
	}
	if len(e.queue.Snapshot()) != 0 {
		e.mu.Unlock()
		return Handle{}, ErrBusy
	}
	h, _, err := g.startTurnLocked(e, prompt, nil, nil, false)
	e.mu.Unlock()
	return h, err
}
