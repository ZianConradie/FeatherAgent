// Package main provides the interactive featheragent setup wizard.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/permissions"
	"gopkg.in/yaml.v3"
)

// setupEntry runs the interactive configuration wizard. It writes only the
// global config, the credential shell fragment and optional prompt files; it
// never removes existing configuration values unless the user replaces them.
func setupEntry(stdin io.Reader, stdout, stderr io.Writer) error {
	reader := bufio.NewReader(stdin)
	prompt := func(label, fallback string) (string, error) {
		if fallback != "" {
			fmt.Fprintf(stdout, "%s [%s]: ", label, fallback)
		} else {
			fmt.Fprintf(stdout, "%s: ", label)
		}
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return fallback, nil
		}
		return line, nil
	}
	askInt := func(label string, fallback int) (int, error) {
		value, err := prompt(label, strconv.Itoa(fallback))
		if err != nil {
			return 0, err
		}
		if value == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%q must be a non-negative integer", value)
		}
		return n, nil
	}

	configDir, err := config.UserConfigDir()
	if err != nil {
		return err
	}
	root := filepath.Join(configDir, "featheragent")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}

	fmt.Fprintln(stdout, "FeatherAgent setup wizard")
	fmt.Fprintln(stdout, "Press Enter to accept the shown value; empty optional settings may be skipped.")

	// ---- Provider -------------------------------------------------------
	name, err := prompt("Provider name (for example openai)", "openai")
	if err != nil {
		return err
	}
	if !validProviderName(name) {
		return fmt.Errorf("provider name %q must use lowercase letters, digits, '-' and '_'", name)
	}
	baseURL, err := prompt("Provider base URL", "https://api.openai.com/v1")
	if err != nil {
		return err
	}
	if baseURL == "" {
		return errors.New("a provider base URL is required")
	}
	envName := strings.ToUpper(sanitizeEnvName(name)) + "_API_KEY"
	envName, err = prompt("Environment variable for the API key", envName)
	if err != nil {
		return err
	}
	if !validEnvName(envName) {
		return fmt.Errorf("%q is not a valid environment variable name", envName)
	}
	apiKey, err := prompt("API key (stored outside the YAML config; leave empty to skip)", "")
	if err != nil {
		return err
	}

	// ---- Models ---------------------------------------------------------
	// Models maps a role to a named profile. Profiles carry the actual model
	// id and reasoning effort, so the "main" role points at the "main"
	// profile and optional roles point at profiles named after the role.
	models := map[string]string{"main": "main"}
	mainModel, err := prompt("Main model name", "")
	if err != nil {
		return err
	}
	if mainModel == "" {
		return errors.New("a main model name is required")
	}

	effort, err := prompt("Main model reasoning effort (low|medium|high|max)", "medium")
	if err != nil {
		return err
	}
	switch effort {
	case "low", "medium", "high", "max":
	default:
		return fmt.Errorf("unknown effort %q", effort)
	}
	subagents := map[string]any{
		"main": map[string]any{
			"model":       mainModel,
			"effort":      effort,
			"description": "Main coding model for ordinary turns.",
		},
	}
	for _, role := range []string{"compaction", "permissions", "service_check"} {
		value, err := prompt(fmt.Sprintf("Model for internal role %s (optional)", role), "")
		if err != nil {
			return err
		}
		if value == "" {
			continue
		}
		if value == mainModel {
			models[role] = "main"
			continue
		}
		models[role] = role
		subagents[role] = map[string]any{
			"model":       value,
			"effort":      "low",
			"description": fmt.Sprintf("Lightweight internal calls (%s).", role),
		}
	}

	// ---- Context and output limits -------------------------------------
	window, err := askInt("Context window tokens (0 = provider default)", 0)
	if err != nil {
		return err
	}
	output, err := askInt("Max output tokens (0 = provider default)", 0)
	if err != nil {
		return err
	}
	context := map[string]any{}
	if window > 0 {
		context["window_tokens"] = window
	}
	if output > 0 {
		context["max_output_tokens"] = output
	}

	// ---- Permission mode ------------------------------------------------
	mode, err := prompt("Default permission mode (plan|manual|auto|bypass)", string(permissions.DefaultMode))
	if err != nil {
		return err
	}
	if _, err := permissions.ParseMode(mode); err != nil {
		return err
	}

	// ---- Validate and write --------------------------------------------
	doc := map[string]any{
		"providers": map[string]any{name: map[string]any{
			"base_url":    baseURL,
			"api_key_env": envName,
		}},
		"models":      models,
		"subagents":   subagents,
		"permissions": map[string]any{"mode": mode},
	}
	if len(context) > 0 {
		doc["context"] = context
	}
	raw, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	var check config.Config
	if err := yaml.Unmarshal(raw, &check); err != nil {
		return fmt.Errorf("generated configuration is invalid: %w", err)
	}
	if err := check.Validate(); err != nil {
		return fmt.Errorf("generated configuration is invalid: %w", err)
	}

	path := filepath.Join(root, "config.yaml")
	if existing, err := os.ReadFile(path); err == nil && len(existing) > 0 {
		backup := path + ".bak"
		if err := os.WriteFile(backup, existing, 0o600); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Existing configuration backed up to %s\n", backup)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Wrote %s\n", path)

	// ---- Credential ----------------------------------------------------
	// Never discard an existing secret: if the user leaves the key empty on a
	// repeat run, keep whatever is already stored in the private file.
	credPath := filepath.Join(root, "credentials.sh")
	keepCredentials := false
	if apiKey == "" {
		if existing, err := os.ReadFile(credPath); err == nil && len(existing) > 0 {
			keepCredentials = true
		}
	}
	if keepCredentials {
		fmt.Fprintf(stdout, "Kept existing %s (leave the key empty to preserve it)\n", credPath)
	} else {
		lines := []string{
			"# FeatherAgent credential environment (source this file or add to your shell profile).",
		}
		if apiKey != "" {
			lines = append(lines, fmt.Sprintf("export %s=%s", envName, shellQuote(apiKey)))
			fmt.Fprintf(stdout, "Wrote %s (contains a secret; keep it private)\n", credPath)
		} else {
			lines = append(lines, fmt.Sprintf("# export %s=...  # set your key here", envName))
			fmt.Fprintf(stdout, "Wrote %s (placeholder; set %s there or in your environment)\n", credPath, envName)
		}
		if err := os.WriteFile(credPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			return err
		}
		if err := config.SecureCredentialFile(credPath); err != nil {
			return fmt.Errorf("secure credentials file ACL: %w", err)
		}
	}

	// ---- Optional prompt files -----------------------------------------
	for _, file := range []struct{ name, label string }{
		{"CORE.md", "Core prompt file"},
		{"SOUL.md", "SOUL prompt file"},
	} {
		target := filepath.Join(root, file.name)
		if _, err := os.Stat(target); err == nil {
			fmt.Fprintf(stdout, "%s already exists, leaving untouched\n", target)
			continue
		}
		content, err := prompt(file.label+" content (optional, leave empty to skip)", "")
		if err != nil {
			return err
		}
		if content == "" {
			continue
		}
		if err := os.WriteFile(target, []byte(content+"\n"), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Wrote %s\n", target)
	}

	fmt.Fprintln(stdout, "Setup complete. Run `featheragent` to start the live TUI.")
	return nil
}

func validProviderName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func sanitizeEnvName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}

func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		if r == '_' && i > 0 {
			continue
		}
		return false
	}
	return true
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
