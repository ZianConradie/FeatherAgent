package permissions

import (
	"encoding/json"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
)

// Evaluate applies deterministic, tool-aware checks. known is false when the
// operation cannot be assessed without a classifier or a human.
func Evaluate(request agent.PermissionRequest) (safe bool, reason string, known bool) {
	switch request.ToolName {
	case "computer_use":
		var input struct {
			Action        string `json:"action"`
			Authorization string `json:"authorization"`
		}
		if err := json.Unmarshal(request.Arguments, &input); err != nil {
			return false, "computer_use arguments could not be parsed", true
		}
		if input.Action == "stop" {
			return true, "computer_use emergency stop only terminates the desktop session", true
		}
		if input.Action == "capabilities" || input.Action == "displays" {
			return true, "computer_use only reports desktop capabilities or display geometry", true
		}
		if input.Action == "authorization" && (input.Authorization == "" || input.Authorization == "status" || input.Authorization == "revoke") {
			return true, "computer_use only inspects or reduces stored desktop authorization", true
		}
		if input.Action == "screenshot" {
			return false, "computer_use captures sensitive desktop content and sends it to the configured model", true
		}
		return false, "computer_use interacts with the desktop and may affect external state", true
	case "read_file":
		return true, "read_file only inspects a protected text file", true
	case "session_search":
		return true, "session_search only reads local session history", true
	case "web_search", "web_fetch":
		return true, request.ToolName + " only reads public web content", true
	case "web_extract":
		return true, "web_extract only reads public web content", true
	case "web_capabilities":
		return true, "web_capabilities only reports local configuration and availability", true
	case "web_crawl":
		return true, "web_crawl only performs bounded public HTTP(S) retrieval", true
	case "web_browse":
		var input struct {
			Actions []struct {
				Type string `json:"type"`
			} `json:"actions"`
		}
		if err := json.Unmarshal(request.Arguments, &input); err != nil {
			return false, "web_browse arguments could not be parsed", true
		}
		for _, action := range input.Actions {
			switch action.Type {
			case "back", "forward", "wait", "scroll":
			case "click", "type", "select":
				return false, "web_browse " + action.Type + " can change remote page state", true
			default:
				return false, "web_browse action is not deterministically read-only", false
			}
		}
		return true, "web_browse only navigates and reads public pages", true
	case "web_recall":
		var input struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(request.Arguments, &input); err != nil {
			return false, "web_recall arguments could not be parsed", true
		}
		if input.Action == "clear" {
			return false, "web_recall clear removes locally cached documents", true
		}
		switch input.Action {
		case "", "search", "recall", "revisions", "diff", "stats":
			return true, "web_recall only reads locally stored documents and cache metadata", true
		default:
			return false, "unknown web_recall action", false
		}
	case "ask_user":
		return true, "ask_user only requests clarification from the user", true
	case "load_tool":
		var input struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(request.Arguments, &input); err != nil {
			return false, "load_tool arguments could not be parsed", true
		}
		if strings.TrimSpace(input.Name) == "" {
			return true, "load_tool without an integration name only lists configured integrations", true
		}
		return false, "load_tool with an integration name may connect to a local or remote MCP server", true
	case "memory":
		var input struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(request.Arguments, &input); err != nil {
			return false, "memory arguments could not be parsed", true
		}
		if input.Action == "read" {
			return true, "memory read only inspects project memory", true
		}
		return false, "memory " + input.Action + " changes project memory", true
	case "todo":
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(request.Arguments, &fields); err != nil {
			return false, "todo arguments could not be parsed", true
		}
		if _, mutates := fields["todos"]; !mutates {
			return true, "todo without a list only reads the checklist", true
		}
		return false, "todo with a list changes task state", true
	case "skill":
		var input struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(request.Arguments, &input); err != nil {
			return false, "skill arguments could not be parsed", true
		}
		if input.Action == "read" {
			return true, "skill read only loads installed instructions", true
		}
		return false, "skill " + input.Action + " changes persistent skill files", true
	case "edit_file", "write_file":
		return false, request.ToolName + " changes the filesystem", true
	case "process":
		var input struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(request.Arguments, &input); err != nil {
			return false, "process arguments could not be parsed", true
		}
		switch input.Action {
		case "list", "poll", "log", "wait":
			return true, "process " + input.Action + " only inspects an owned process", true
		case "write", "submit", "close", "kill", "handoff":
			return false, "process " + input.Action + " mutates an owned process", true
		default:
			return false, "unknown process action", false
		}
	case "terminal":
		var input struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(request.Arguments, &input); err != nil {
			return false, "terminal arguments could not be parsed", true
		}
		return AnalyzeCommand(input.Command)
	default:
		return false, "tool " + request.ToolName + " has no deterministic read-only classification", false
	}
}

// AnalyzeCommand decides whether a shell command is provably read-only.
//
// Auto mode relies on this before a command reaches the shell. It is
// intentionally conservative: any shell operator, composition, redirection,
// substitution, environment assignment, path-qualified executable or command
// that is not on the read-only list is treated as a side effect. Indirect
// filesystem access is therefore blocked rather than guessed at.
func AnalyzeCommand(command string) (safe bool, reason string, known bool) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false, "command is empty", false
	}
	for _, bad := range []string{"\n", "\r", ";", "|", "&", ">", "<", "`", "$(", "${", "<(", ">(", "\\\n"} {
		if strings.Contains(trimmed, bad) {
			return false, "command contains a shell operator or composition", true
		}
	}
	tokens := strings.Fields(trimmed)
	if len(tokens) == 0 {
		return false, "command is empty", false
	}
	if strings.Contains(tokens[0], "=") {
		return false, "environment assignments are not allowed in read-only commands", true
	}
	program := tokens[0]
	if strings.ContainsAny(program, "/\\") {
		return false, "path-qualified executables cannot be verified as read-only", true
	}
	args := tokens[1:]
	switch program {
	case "pwd", "ls", "cat", "head", "tail", "wc", "nl", "grep", "file", "stat", "du", "df",
		"basename", "dirname", "realpath", "readlink", "which", "type", "id", "uname", "uptime",
		"true", "echo", "printf", "test", "[":
		return true, program + " is a read-only inspection command", true
	case "date":
		if hasAny(args, "--set", "-s") {
			return false, "date --set changes the system clock", true
		}
		return true, "date only prints the clock", true
	case "tree":
		if hasAny(args, "-o") {
			return false, "tree -o writes a file", true
		}
		return true, "tree only lists paths", true
	case "rg":
		if hasAny(args, "--pre", "--pre-glob") {
			return false, "rg --pre runs an arbitrary command", true
		}
		return true, "rg only searches files", true
	case "find":
		if hasAny(args, "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls") {
			return false, "find action can modify the filesystem or execute commands", true
		}
		return true, "find only walks directories", true
	case "git":
		return analyzeGit(args)
	case "go":
		return analyzeGo(args)
	case "cargo":
		return analyzeCargo(args)
	default:
		return false, "command " + program + " is not on the read-only list", false
	}
}

func analyzeGit(args []string) (bool, string, bool) {
	if len(args) == 0 {
		return false, "git requires a read-only subcommand", false
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "status", "log", "diff", "show", "blame", "grep", "rev-parse", "rev-list",
		"ls-files", "ls-tree", "cat-file", "describe", "shortlog", "whatchanged",
		"reflog", "merge-base", "name-rev", "check-ignore":
		// `--output` writes a file, `--ext-diff`/`--textconv` execute external
		// programs, and a custom pager can run arbitrary commands.
		if hasAny(rest, "--output", "--ext-diff", "--textconv", "--open-files-in-pager") {
			return false, "git " + sub + " request can write files or execute a helper", true
		}
		return true, "git " + sub + " is read-only", true
	case "branch":
		if len(rest) == 0 || hasOnlyFlags(rest, "-a", "-r", "-v", "-vv", "--list", "--show-current", "--contains", "--merged", "--no-merged", "--sort", "--format") {
			return true, "git branch only lists branches", true
		}
		return false, "git branch with these arguments can create, move or delete branches", true
	case "tag":
		if len(rest) == 0 || hasAny(rest, "-l", "--list", "-n", "--verify") {
			return true, "git tag only lists tags", true
		}
		return false, "git tag with these arguments can create or delete tags", true
	case "remote":
		if len(rest) == 0 || hasOnlyFlags(rest, "-v", "--verbose", "show", "get-url") {
			return true, "git remote only lists remotes", true
		}
		return false, "git remote with these arguments can modify remotes", true
	case "config":
		if hasAny(rest, "--get", "--get-all", "--get-regexp", "--list", "-l") {
			return true, "git config only reads configuration", true
		}
		return false, "git config without a read-only flag can write configuration", true
	case "stash":
		if len(rest) > 0 && (rest[0] == "list" || rest[0] == "show") {
			return true, "git stash " + rest[0] + " only inspects stashes", true
		}
		return false, "git stash with these arguments can modify stashes", true
	case "worktree":
		if len(rest) > 0 && rest[0] == "list" {
			return true, "git worktree list is read-only", true
		}
		return false, "git worktree with these arguments can modify the working tree", true
	default:
		return false, "git " + sub + " is not on the read-only list", true
	}
}

func analyzeGo(args []string) (bool, string, bool) {
	if len(args) == 0 {
		return false, "go requires a read-only subcommand", false
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "version", "doc", "list":
		return true, "go " + sub + " is read-only", true
	case "env":
		if hasAny(rest, "-w", "-u", "--write", "--unset") {
			return false, "go env can write configuration", true
		}
		return true, "go env only prints configuration", true
	default:
		return false, "go " + sub + " can write build output or module files", true
	}
}

func analyzeCargo(args []string) (bool, string, bool) {
	if len(args) == 0 {
		return false, "cargo requires a read-only subcommand", false
	}
	sub := args[0]
	switch sub {
	case "version", "metadata", "tree":
		return true, "cargo " + sub + " is read-only", true
	case "search":
		return true, "cargo search only reads the registry", true
	default:
		return false, "cargo " + sub + " can write build output or dependencies", true
	}
}

func hasAny(args []string, flags ...string) bool {
	for _, arg := range args {
		for _, flag := range flags {
			if arg == flag || strings.HasPrefix(arg, flag+"=") {
				return true
			}
		}
	}
	return false
}

// hasOnlyFlags accepts a list only when every token is one of the allowed
// flags or a value attached to the last flag. Bare positional arguments are
// rejected because they can name a new branch or tag.
func hasOnlyFlags(args []string, allowed ...string) bool {
	set := make(map[string]bool, len(allowed))
	for _, flag := range allowed {
		set[flag] = true
	}
	for _, arg := range args {
		if set[arg] {
			continue
		}
		if strings.HasPrefix(arg, "--") && strings.Contains(arg, "=") {
			if set[strings.SplitN(arg, "=", 2)[0]] {
				continue
			}
		}
		return false
	}
	return true
}
