package tui

import "strings"

type SlashCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Usage       string `json:"usage,omitempty"`
}

// Commands is the single source of built-in TUI/GUI slash-command help.
var Commands = []SlashCommand{
	{"/btw", "Ask a side question without interrupting the current turn", "/btw <prompt>"},
	{"/cancel", "Cancel the active turn", ""},
	{"/clear", "Clear completed tool panes", ""},
	{"/compact", "Compact conversation context", ""},
	{"/copy", "Copy the latest assistant message", ""},
	{"/goal", "Start, check or stop a goal mode", "/goal <objective> · /goal status · /goal stop"},
	{"/help", "Show available commands and shortcuts", ""},
	{"/instructions", "Inspect active FEATHER.md and AGENTS.md files", ""},
	{"/mcp", "Manage MCP integrations", ""},
	{"/model", "Choose model and reasoning effort", ""},
	{"/new", "Create a new session", ""},
	{"/permissions", "Choose the permission mode", "/permissions [plan|manual|auto|bypass]"},
	{"/providers", "Manage model providers", ""},
	{"/quit", "Exit the TUI", ""},
	{"/sessions", "Switch sessions", ""},
	{"/settings", "Edit configuration", ""},
	{"/skills", "Browse or invoke skills", "/skills [name]"},
	{"/steer", "Steer the active turn", "/steer <prompt>"},
	{"/usage", "Show token and cost usage", ""},
}

var DesktopCommands = []SlashCommand{
	{"/goal", "Start, check or stop a goal mode", "/goal <objective> · /goal status · /goal stop"},
	{"/cancel", "Cancel the active turn", ""},
	{"/clear", "Clear completed tool panes", ""},
	{"/copy", "Copy the latest assistant message", ""},
	{"/model", "Focus the model picker", ""},
	{"/new", "Create a new session", ""},
	{"/permissions", "Choose the permission mode", "/permissions [plan|manual|auto|bypass]"},
	{"/settings", "Edit configuration", ""},
	{"/usage", "Show token and cost usage", ""},
}

// slashCommands is derived from Commands so completion, help and validation stay
// in sync. Commands that take an argument end with a space so prefix matching
// only fires once an argument is (possibly) present.
var slashCommands = func() []string {
	out := make([]string, 0, len(Commands))
	for _, command := range Commands {
		if command.Usage != "" {
			out = append(out, command.Name+" ")
		} else {
			out = append(out, command.Name)
		}
	}
	return out
}()

func commandHelpText() string {
	parts := make([]string, 0, len(Commands))
	for _, command := range Commands {
		if command.Usage != "" {
			parts = append(parts, command.Usage)
		} else {
			parts = append(parts, command.Name)
		}
	}
	return "Commands: " + strings.Join(parts, " · ") + "\n\nEnter queues a message while a turn runs. Tab changes focus inside a client and Ctrl+Tab moves focus out of a nested subagent client; Tab also completes a slash command. PgUp/PgDn scroll. Ctrl+Enter adds a line. Goal mode: /goal <objective> starts goal mode, /goal status shows active goal, /goal stop ends it. Installed skills can be invoked as /<skill-name>."
}

func commandMatches(prefix string) []string {
	var matches []string
	for _, command := range slashCommands {
		if strings.HasPrefix(command, prefix) {
			matches = append(matches, command)
		}
	}
	return matches
}
