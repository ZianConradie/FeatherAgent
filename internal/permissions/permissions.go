// Package permissions enforces FeatherAgent's runtime permission modes.
//
// Checks are attached to the agent runtime and run before a tool executes.
// They are deliberately independent of prompt text: a model can neither grant
// itself authority nor talk its way past a denied operation.
package permissions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/featheragent/featheragent/internal/agent"
)

// Mode is a user-selected permission mode.
type Mode string

const (
	// ModePlan permits native read-only operations and blocks side effects.
	// Terminal execution stays disabled until sandbox hardening is complete.
	ModePlan Mode = "plan"
	// ModeManual asks the user to approve every tool call.
	ModeManual Mode = "manual"
	// ModeAuto uses deterministic checks plus the configured classifier model.
	ModeAuto Mode = "auto"
	// ModeBypass skips interactive approval while keeping tool correctness
	// and process-ownership safeguards.
	ModeBypass Mode = "bypass"
)

// DefaultMode is used when configuration does not select one. Manual is the
// fail-closed choice: nothing runs without approval.
const DefaultMode = ModeManual

// ErrCannotElevate is returned when a child tries to change the mode its
// parent owns. Subagents inherit their parent's authority.
var ErrCannotElevate = errors.New("subagent permissions cannot be changed independently")

// ParseMode validates a configured or user-entered mode name.
func ParseMode(raw string) (Mode, error) {
	switch Mode(strings.ToLower(strings.TrimSpace(raw))) {
	case ModePlan:
		return ModePlan, nil
	case ModeManual:
		return ModeManual, nil
	case ModeAuto:
		return ModeAuto, nil
	case ModeBypass:
		return ModeBypass, nil
	default:
		return "", fmt.Errorf("unknown permission mode %q (use plan, manual, auto or bypass)", raw)
	}
}

// Valid reports whether the mode is one of the four supported modes.
func (m Mode) Valid() bool {
	switch m {
	case ModePlan, ModeManual, ModeAuto, ModeBypass:
		return true
	default:
		return false
	}
}

func (m Mode) String() string { return string(m) }

// Prompter asks a human whether an operation may proceed. TUI implementations
// render a blocking approval overlay; a nil prompter means "cannot ask", which
// always denies in modes that require approval.
type Prompter interface {
	Approve(context.Context, ApprovalInfo) (bool, error)
}

// ApprovalInfo describes the operation a user is being asked to approve.
type ApprovalInfo struct {
	ToolName  string
	Arguments string
	Reason    string
}

// Classifier judges operations that deterministic checks cannot settle.
type Classifier interface {
	// Safe reports whether the request may run without human approval.
	Safe(context.Context, agent.PermissionRequest) (bool, error)
}

// Manager implements agent.Authorizer. A child manager (created with Inherit)
// always delegates to its parent so a subagent can never exceed, or
// independently widen, its parent's permissions.
type Manager struct {
	mu         sync.Mutex
	mode       Mode
	classifier Classifier
	prompter   Prompter
	broker     *Broker
	parent     *Manager
	forked     bool
}

// New creates a manager in the given mode. Unknown modes fall back to Manual.
func New(mode Mode) *Manager {
	if !mode.Valid() {
		mode = DefaultMode
	}
	return &Manager{mode: mode, broker: NewBroker()}
}

// Inherit creates a child manager that shares the parent's approval broker and
// authority. It can never change mode independently.
func (m *Manager) Inherit() *Manager {
	return &Manager{parent: m, broker: m.Broker()}
}

// Fork creates a child manager with its own approval broker and prompter so a
// nested client can route requests independently. The effective mode, and any
// live restriction applied by the parent, still comes from the parent.
func (m *Manager) Fork() *Manager {
	return &Manager{parent: m, broker: NewBroker(), forked: true}
}

// Mode returns the effective mode.
func (m *Manager) Mode() Mode {
	if m.parent != nil {
		return m.parent.Mode()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mode
}

// SetMode changes the mode of a top-level manager.
func (m *Manager) SetMode(mode Mode) error {
	if !mode.Valid() {
		return fmt.Errorf("unknown permission mode %q", mode)
	}
	if m.parent != nil {
		return ErrCannotElevate
	}
	m.mu.Lock()
	m.mode = mode
	m.mu.Unlock()
	return nil
}

// SetClassifier installs the model that Auto mode consults when deterministic
// checks are inconclusive.
func (m *Manager) SetClassifier(classifier Classifier) {
	if m.parent != nil && !m.forked {
		m.parent.SetClassifier(classifier)
		return
	}
	m.mu.Lock()
	m.classifier = classifier
	m.mu.Unlock()
}

// SetPrompter installs the human approval surface.
func (m *Manager) SetPrompter(prompter Prompter) {
	if m.parent != nil && !m.forked {
		m.parent.SetPrompter(prompter)
		return
	}
	m.mu.Lock()
	m.prompter = prompter
	m.mu.Unlock()
}

// Broker returns the channel over which approval requests are delivered. A TUI
// waits on it and answers with Approval.Respond.
func (m *Manager) Broker() *Broker {
	if m.parent != nil && !m.forked {
		return m.parent.Broker()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broker == nil {
		m.broker = NewBroker()
	}
	return m.broker
}

// Authorize implements agent.Authorizer.
func (m *Manager) Authorize(ctx context.Context, request agent.PermissionRequest) (agent.PermissionDecision, error) {
	if m.parent != nil && !m.forked {
		return m.parent.Authorize(ctx, request)
	}
	// An emergency stop can only terminate this runtime's authorized desktop
	// session. It is safe to permit in every mode so it remains available even
	// when an approval UI is stalled or the agent is cancelling work.
	if request.ToolName == "computer_use" && computerUseAction(request.Arguments) == "stop" {
		return allow("computer-use emergency stop terminates the desktop session")
	}
	root := m
	for root.parent != nil {
		root = root.parent
	}
	switch root.Mode() {
	case ModeBypass:
		return allow("bypass mode")
	case ModePlan:
		if request.ToolName == "load_tool" {
			return deny("plan mode blocks MCP integration discovery and loading")
		}
		if request.ToolName == "terminal" {
			return deny("plan mode terminal execution is disabled until sandbox Unix socket isolation is hardened")
		}
		if safe, reason, known := Evaluate(request); known && safe {
			return allow(reason)
		} else if known {
			return deny("plan mode blocks side-effecting operations: " + reason)
		}
		return deny("plan mode cannot verify that this operation is read-only")
	case ModeManual:
		return m.ask(ctx, request, "manual mode requires approval for every tool call")
	case ModeAuto:
		if safe, reason, known := Evaluate(request); known {
			if safe {
				return allow(reason)
			}
			return m.ask(ctx, request, "operation may modify state: "+reason)
		}
		classifier := m.classifierFor()
		if classifier == nil {
			return m.ask(ctx, request, "no permission classifier is configured and the operation could not be assessed")
		}
		safe, err := classifier.Safe(ctx, request)
		if err != nil {
			return m.ask(ctx, request, "classification failed, so approval is required: "+err.Error())
		}
		if safe {
			return allow("permission classifier approved the operation")
		}
		return m.ask(ctx, request, "permission classifier requested human approval")
	default:
		return deny("unknown permission mode")
	}
}

func computerUseAction(raw json.RawMessage) string {
	var input struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return ""
	}
	return input.Action
}

func (m *Manager) classifierFor() Classifier {
	for current := m; current != nil; current = current.parent {
		current.mu.Lock()
		classifier := current.classifier
		current.mu.Unlock()
		if classifier != nil {
			return classifier
		}
	}
	return nil
}

// ask blocks on human approval. A missing prompter is a denial, never an
// implicit allow.
func (m *Manager) ask(ctx context.Context, request agent.PermissionRequest, reason string) (agent.PermissionDecision, error) {
	m.mu.Lock()
	prompter := m.prompter
	m.mu.Unlock()
	if prompter == nil {
		return deny(reason + "; no approval surface is available")
	}
	ok, err := prompter.Approve(ctx, ApprovalInfo{ToolName: request.ToolName, Arguments: string(request.Arguments), Reason: reason})
	if err != nil {
		return deny("approval failed: " + err.Error())
	}
	if !ok {
		return deny("user denied the operation")
	}
	return allow("user approved the operation")
}

func allow(reason string) (agent.PermissionDecision, error) {
	return agent.PermissionDecision{Allowed: true, Reason: reason}, nil
}

func deny(reason string) (agent.PermissionDecision, error) {
	return agent.PermissionDecision{Allowed: false, Reason: reason}, nil
}
