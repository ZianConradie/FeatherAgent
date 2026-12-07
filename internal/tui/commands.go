package tui

import "strings"

var slashCommands = []string{"/btw ", "/cancel", "/help", "/permissions ", "/quit", "/steer "}

func commandMatches(prefix string) []string {
	var matches []string
	for _, command := range slashCommands {
		if strings.HasPrefix(command, prefix) {
			matches = append(matches, command)
		}
	}
	return matches
}
