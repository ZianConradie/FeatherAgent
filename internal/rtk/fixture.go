package rtk

import "strings"

// WindowsRTKFixtureBody translates the small portable test fixture language
// into cmd.exe commands. It is exported only for integration fixtures.
func WindowsRTKFixtureBody(body string) string {
	replacements := []struct{ old, new string }{
		{"printf 'compressed'", "<nul set /p =compressed"}, {"printf 'COMPRESSED'", "<nul set /p =COMPRESSED"},
		{"echo 'broken' >&2; exit 2", "echo broken 1>&2 & exit /b 2"},
		{"echo 'filter exploded' >&2; exit 3", "echo filter exploded 1>&2 & exit /b 3"},
		{"sleep 0.2; printf 'short'", "ping -n 2 127.0.0.1 >NUL & echo short"}, {"cat", "more"},
	}
	for _, pair := range replacements {
		body = strings.ReplaceAll(body, pair.old, pair.new)
	}
	return body
}
