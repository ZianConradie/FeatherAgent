package tui

import "strings"

// slashCommands lists every built-in slash command. Commands that take an
// argument end with a space so prefix matching only fires once an argument
// is (possibly) present.
var slashCommands = []string{
	"/btw ", "/cancel", "/clear", "/compact", "/copy", "/help", "/mcp", "/model", "/new",
	"/permissions ", "/providers", "/quit", "/sessions", "/settings",
	"/skills ", "/steer ", "/usage",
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
