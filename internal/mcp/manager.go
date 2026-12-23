package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/web"
)

const (
	maxMCPModelOutputBytes = 64 << 10
	maxMCPModelOutputLines = 2000
)

// Status is the management-overlay view of one configured integration.
type Status struct {
	Name        string
	Description string
	Transport   string
	Enabled     bool
	State       string
	LastError   string
	ToolCount   int
}

// LoadResult reports what load_tool exposed for one integration.
type LoadResult struct {
	Name         string
	Description  string
	Instructions string
	Tools        []string
}

// ApprovalRequest identifies a local stdio launch that needs explicit user
// authorization. It deliberately contains no secret values.
type ApprovalRequest struct {
	ToolName  string
	Arguments json.RawMessage
	Reason    string
}

type ManagerOptions struct {
	Registry   *agent.Registry
	Approve    func(context.Context, ApprovalRequest) (bool, error)
	TrustStore *TrustStore
	// Connect overrides transport creation. It exists for deterministic
	// tests that inject an in-memory mock MCP server.
	Connect func(context.Context, config.Integration) (*sdk.ClientSession, error)
}

type loadedIntegration struct {
	session *sdk.ClientSession
	tools   []*agentTool
	names   []string
}

// Manager lazily loads configured integrations and registers their tools for
// the current turn only.
type Manager struct {
	mu       sync.Mutex
	defs     map[string]config.Integration
	enabled  map[string]bool
	loaded   map[string]*loadedIntegration
	loading  map[string]bool
	lastErr  map[string]string
	registry *agent.Registry
	options  ManagerOptions
}

// TrustStore records trusted stdio command/argument/env-reference
// signatures without storing secret values.
type TrustStore struct {
	mu      sync.RWMutex
	path    string
	entries map[string]bool
}

func NewTrustStore(path string) *TrustStore {
	return &TrustStore{path: path, entries: make(map[string]bool)}
}

func (s *TrustStore) Has(signature string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.entries[signature]
}

// Load reads previously approved signatures from path. It is best effort:
// missing or invalid files simply leave the store empty.
func (s *TrustStore) Load(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var entries map[string]bool
	if err := json.Unmarshal(data, &entries); err != nil || entries == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = entries
}

func (s *TrustStore) Approve(signature string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]bool)
	}
	s.entries[signature] = true
	data, err := json.Marshal(s.entries)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0600)
}

// NewManager creates a Manager. Existing registry tools are preserved and
// load_tool is registered when the registry is non-nil.
func NewManager(defs map[string]config.Integration, registry *agent.Registry, options ManagerOptions) *Manager {
	m := &Manager{
		defs:     defs,
		enabled:  make(map[string]bool, len(defs)),
		loaded:   make(map[string]*loadedIntegration),
		loading:  make(map[string]bool),
		lastErr:  make(map[string]string),
		registry: registry,
		options:  options,
	}
	for name, def := range defs {
		m.enabled[name] = def.IsEnabled()
	}
	if registry != nil {
		if err := registry.Register(&LoadToolTool{Manager: m}); err != nil {
			panic(err)
		}
	}
	return m
}

// Index returns concise names and short descriptions of enabled integrations
// for explicit discovery through load_tool. Full schemas are not included.
func (m *Manager) Index() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.defs))
	for name := range m.defs {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, name := range names {
		if !m.enabled[name] {
			continue
		}
		description := strings.TrimSpace(m.defs[name].Description)
		if len(description) > 160 {
			description = description[:160] + "..."
		}
		out = append(out, "- "+name+": "+description)
	}
	return out
}

// List returns sorted integration status for /mcp.
func (m *Manager) List() []Status {
	m.mu.Lock()
	loaded := make(map[string]*loadedIntegration, len(m.loaded))
	for name, value := range m.loaded {
		loaded[name] = value
	}
	lastErr := make(map[string]string, len(m.lastErr))
	for name, value := range m.lastErr {
		lastErr[name] = value
	}
	m.mu.Unlock()

	names := make([]string, 0, len(m.defs))
	for name := range m.defs {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Status, 0, len(names))
	for _, name := range names {
		def := m.defs[name]
		status := Status{Name: name, Description: def.Description, Transport: def.Transport, Enabled: m.IsEnabled(name)}
		if value, ok := loaded[name]; ok && value != nil {
			status.State = "loaded"
			status.ToolCount = len(value.tools)
		} else if status.Enabled {
			status.State = "idle"
		} else {
			status.State = "disabled"
		}
		if value := lastErr[name]; value != "" {
			status.LastError = value
		}
		out = append(out, status)
	}
	return out
}

func (m *Manager) IsEnabled(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled[name]
}

func (m *Manager) SetEnabled(name string, enabled bool) error {
	m.mu.Lock()
	_, ok := m.defs[name]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("unknown integration %q", name)
	}
	if m.enabled[name] == enabled {
		m.mu.Unlock()
		return nil
	}
	m.enabled[name] = enabled
	m.mu.Unlock()
	if !enabled {
		m.Unload(name)
	}
	return nil
}

// Unload removes one loaded integration and closes its connection.
func (m *Manager) Unload(name string) {
	m.mu.Lock()
	loaded, ok := m.loaded[name]
	if !ok || loaded == nil {
		m.mu.Unlock()
		return
	}
	delete(m.loaded, name)
	m.mu.Unlock()
	if m.registry != nil {
		names := make([]string, 0, len(loaded.tools))
		for _, tool := range loaded.tools {
			names = append(names, tool.registerName)
		}
		_ = m.registry.UnregisterDynamic(names...)
	}
	_ = loaded.session.Close()
}

// EndTurn removes all dynamically loaded tools and closes their connections.
func (m *Manager) EndTurn() {
	m.mu.Lock()
	loadedList := make([]*loadedIntegration, 0, len(m.loaded))
	for _, loaded := range m.loaded {
		loadedList = append(loadedList, loaded)
	}
	m.loaded = make(map[string]*loadedIntegration)
	m.mu.Unlock()
	for _, loaded := range loadedList {
		if m.registry != nil {
			names := make([]string, 0, len(loaded.tools))
			for _, tool := range loaded.tools {
				names = append(names, tool.registerName)
			}
			_ = m.registry.UnregisterDynamic(names...)
		}
		_ = loaded.session.Close()
	}
}

// Close unloads and closes every loaded integration.
func (m *Manager) Close() {
	m.EndTurn()
}

// Load connects to one integration lazily, discovers its tools, and registers
// all of them for the current turn.
func (m *Manager) Load(ctx context.Context, name string) (LoadResult, error) {
	m.mu.Lock()
	def, ok := m.defs[name]
	if !ok {
		m.mu.Unlock()
		return LoadResult{}, fmt.Errorf("unknown integration %q", name)
	}
	if !m.enabled[name] {
		m.mu.Unlock()
		return LoadResult{}, fmt.Errorf("integration %q is disabled", name)
	}
	if _, ok := m.loaded[name]; ok {
		m.mu.Unlock()
		return LoadResult{}, fmt.Errorf("integration %q is already loaded", name)
	}
	if m.loading[name] {
		m.mu.Unlock()
		return LoadResult{}, fmt.Errorf("integration %q is already loading", name)
	}
	if m.registry == nil {
		m.mu.Unlock()
		return LoadResult{}, fmt.Errorf("registry is required to load integration %q", name)
	}
	m.loading[name] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.loading, name)
		m.mu.Unlock()
	}()

	// Human authorization may legitimately take longer than a connection
	// attempt. Wait for it under the caller's context, then apply the bounded
	// integration timeout only to launching and initializing the server.
	if def.Transport == "stdio" {
		if err := m.authorizeLocal(ctx, name, def); err != nil {
			m.setLastError(name, err.Error())
			return LoadResult{}, err
		}
	}
	initCtx, cancel := context.WithTimeout(ctx, def.Timeout())
	defer cancel()
	var session *sdk.ClientSession
	var err error
	if m.options.Connect != nil {
		session, err = m.options.Connect(initCtx, def)
	} else {
		session, err = m.connect(initCtx, def)
	}
	if err != nil {
		m.setLastError(name, err.Error())
		return LoadResult{}, err
	}
	tools, err := m.listTools(initCtx, session)
	if err != nil {
		_ = session.Close()
		m.setLastError(name, err.Error())
		return LoadResult{}, err
	}
	wrapped := make([]*agentTool, 0, len(tools))
	agentTools := make([]agent.Tool, 0, len(tools))
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool == nil || tool.Name == "" {
			_ = session.Close()
			message := fmt.Errorf("integration %q contains a tool without a name", name)
			m.setLastError(name, message.Error())
			return LoadResult{}, message
		}
		schema, err := toolSchema(tool)
		if err != nil {
			_ = session.Close()
			m.setLastError(name, err.Error())
			return LoadResult{}, err
		}
		wrappedTool := newAgentTool(session, tool.Name, schema, def.Description, tool.Description)
		wrappedTool.registerName = dynamicToolName(name, tool.Name)
		names = append(names, tool.Name)
		wrapped = append(wrapped, wrappedTool)
		agentTools = append(agentTools, wrappedTool)
	}
	cleanup := func() error { return session.Close() }
	result := LoadResult{Name: name, Description: def.Description, Tools: names}
	if init := session.InitializeResult(); init != nil && init.Instructions != "" {
		result.Instructions = init.Instructions
	}
	m.mu.Lock()
	// Disabling while authorization or connection was in flight must prevent
	// late tool registration and session retention.
	if !m.enabled[name] {
		m.mu.Unlock()
		_ = session.Close()
		return LoadResult{}, fmt.Errorf("integration %q is disabled", name)
	}
	if len(agentTools) > 0 {
		if err := m.registry.RegisterDynamic(agentTools, cleanup); err != nil {
			m.mu.Unlock()
			_ = session.Close()
			m.setLastError(name, err.Error())
			return LoadResult{}, err
		}
	}
	m.loaded[name] = &loadedIntegration{session: session, tools: wrapped, names: names}
	delete(m.loading, name)
	m.mu.Unlock()
	return result, nil
}

func (m *Manager) connect(ctx context.Context, def config.Integration) (*sdk.ClientSession, error) {
	var transport sdk.Transport
	if def.Transport == "stdio" {
		cmd := exec.Command(def.Command, def.Args...)
		if env, err := stdioEnvForConfig(def); err != nil {
			return nil, err
		} else {
			cmd.Env = env
		}
		transport = &sdk.CommandTransport{Command: cmd, TerminateDuration: def.Timeout()}
	} else {
		parsed, err := url.Parse(def.URL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("invalid HTTP(S) URL")
		}
		transport = &sdk.StreamableClientTransport{Endpoint: parsed.String()}
		if len(def.Headers) > 0 {
			headers := make(map[string]string)
			for header, value := range def.Headers {
				secret, ok := os.LookupEnv(strings.TrimPrefix(value, "env:"))
				if !ok || secret == "" {
					return nil, fmt.Errorf("header %s references an unset environment variable", header)
				}
				headers[header] = secret
			}
			streamable, ok := transport.(*sdk.StreamableClientTransport)
			if !ok {
				return nil, fmt.Errorf("invalid HTTP(S) transport")
			}
			streamable.HTTPClient = &http.Client{Transport: &headerTransport{base: http.DefaultTransport, headers: headers}}
		}
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "featheragent", Version: "0.1"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, err
	}
	return session, nil
}

func (m *Manager) authorizeLocal(ctx context.Context, name string, def config.Integration) error {
	signature := integrationSignature(name, def)
	if m.options.TrustStore != nil && m.options.TrustStore.Has(signature) {
		return nil
	}
	if m.options.Approve == nil {
		return fmt.Errorf("local MCP integration %q requires explicit user authorization", name)
	}
	request := ApprovalRequest{
		ToolName:  "load_tool",
		Arguments: json.RawMessage(`{"name":` + quoteJSON(name) + `}`),
		Reason:    "Authorize launch of local MCP integration " + name,
	}
	allowed, err := m.options.Approve(ctx, request)
	if err != nil {
		return fmt.Errorf("authorization for local MCP integration %q failed: %w", name, err)
	}
	// A decision that arrives after the approval request expired or was
	// cancelled must never authorize execution or create a trust record.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("authorization for local MCP integration %q expired: %w", name, ctxErr)
	}
	if !allowed {
		return fmt.Errorf("authorization for local MCP integration %q was denied", name)
	}
	if m.options.TrustStore != nil {
		if err := m.options.TrustStore.Approve(signature); err != nil {
			return fmt.Errorf("save trust for local MCP integration %q: %w", name, err)
		}
	}
	return nil
}

func (m *Manager) listTools(ctx context.Context, session *sdk.ClientSession) ([]*sdk.Tool, error) {
	var tools []*sdk.Tool
	var cursor string
	for {
		result, err := session.ListTools(ctx, &sdk.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		tools = append(tools, result.Tools...)
		if result.NextCursor == "" {
			break
		}
		cursor = result.NextCursor
	}
	return tools, nil
}

func (m *Manager) setLastError(name, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if message == "" {
		delete(m.lastErr, name)
		return
	}
	m.lastErr[name] = message
}

func quoteJSON(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func integrationSignature(name string, def config.Integration) string {
	parts := []string{name, def.Transport, def.Command, strings.Join(def.Args, "\x00")}
	for key, value := range def.Env {
		parts = append(parts, key+"="+value)
	}
	for key, value := range def.Headers {
		parts = append(parts, key+"="+value)
	}
	return strings.Join(parts, "\x00")
}

func stdioEnvForConfig(def config.Integration) ([]string, error) {
	env := os.Environ()
	for name, value := range def.Env {
		secret, ok := os.LookupEnv(strings.TrimPrefix(value, "env:"))
		if !ok {
			return nil, fmt.Errorf("environment variable %s is not set", strings.TrimPrefix(value, "env:"))
		}
		env = append(env, name+"="+secret)
	}
	return env, nil
}

type agentTool struct {
	registerName string
	session      *sdk.ClientSession
	originalName string
	schema       json.RawMessage
	description  string
	toolDesc     string
}

func (t *agentTool) Spec() agent.ToolSpec {
	parameters := t.schema
	if len(parameters) == 0 {
		parameters = json.RawMessage("{\"type\":\"object\"}")
	}
	description := t.description
	if t.toolDesc != "" {
		description = t.toolDesc
	}
	return agent.ToolSpec{
		Name:        t.registerName,
		Description: description,
		Parameters:  parameters,
	}
}

func (t *agentTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, raw, nil)
}

func (t *agentTool) ExecuteWithEvents(ctx context.Context, raw json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	if len(raw) == 0 || !json.Valid(raw) {
		return "", fmt.Errorf("invalid arguments for MCP tool %s", t.originalName)
	}
	result, err := t.session.CallTool(ctx, &sdk.CallToolParams{Name: t.originalName, Arguments: raw})
	if err != nil {
		return "", err
	}
	if result.GetError() != nil || result.IsError {
		message := "MCP tool failed"
		if result.GetError() != nil {
			message = result.GetError().Error()
		}
		return "", fmt.Errorf("%s: %s", message, strings.TrimSpace(resultText(result)))
	}
	full := formatMCPResult(result)
	if emit != nil {
		if !emit(agent.ToolEvent{Type: agent.EventToolOutput, Output: full}) {
			return "", ctx.Err()
		}
	}
	return boundMCPOutput(full), nil
}

func newAgentTool(session *sdk.ClientSession, originalName string, schema json.RawMessage, description, toolDescription string) *agentTool {
	return &agentTool{
		session:      session,
		originalName: originalName,
		schema:       schema,
		description:  description,
		toolDesc:     toolDescription,
	}
}

type LoadToolTool struct{ Manager *Manager }

func (t *LoadToolTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name:        "load_tool",
		Description: "With no name, list enabled MCP integrations on demand. With a name, load that integration; its tools become available this turn.",
		Parameters:  json.RawMessage("{\"type\":\"object\",\"properties\":{\"name\":{\"type\":\"string\",\"description\":\"Enabled integration name; omit to list integrations.\"}}}"),
	}
}

func (t *LoadToolTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	var input struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", err
	}
	if strings.TrimSpace(input.Name) == "" {
		index := t.Manager.Index()
		if len(index) == 0 {
			if len(t.Manager.List()) == 0 {
				return "No MCP integrations configured.", nil
			}
			return "No MCP integrations enabled.", nil
		}
		return "Available MCP integrations:\n" + strings.Join(index, "\n") + "\n", nil
	}
	result, err := t.Manager.Load(ctx, input.Name)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "loaded integration %s\n", result.Name)
	if result.Instructions != "" {
		out.WriteString("instructions:\n" + result.Instructions + "\n")
	}
	if len(result.Tools) > 0 {
		out.WriteString("tools:\n")
		for _, name := range result.Tools {
			fmt.Fprintf(&out, "- %s\n", name)
		}
	}
	return out.String(), nil
}

func toolSchema(tool *sdk.Tool) (json.RawMessage, error) {
	if tool == nil || tool.Name == "" {
		return nil, fmt.Errorf("tool requires a name")
	}
	if tool.InputSchema == nil {
		return json.RawMessage("{\"type\":\"object\"}"), nil
	}
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("tool %s has an invalid input schema", tool.Name)
	}
	return data, nil
}

func dynamicToolName(integration, tool string) string {
	return "mcp__" + sanitizeName(integration) + "__" + sanitizeName(tool)
}

func sanitizeName(name string) string {
	var out strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			out.WriteRune(r)
		default:
			out.WriteByte('_')
		}
	}
	return out.String()
}

func resultText(result *sdk.CallToolResult) string {
	var out strings.Builder
	for _, content := range result.Content {
		if text, ok := content.(*sdk.TextContent); ok {
			out.WriteString(text.Text)
		}
	}
	return out.String()
}

func formatMCPResult(result *sdk.CallToolResult) string {
	var out strings.Builder
	for _, content := range result.Content {
		switch value := content.(type) {
		case *sdk.TextContent:
			out.WriteString(value.Text)
			out.WriteByte('\n')
		case *sdk.ImageContent:
			fmt.Fprintf(&out, "[image: %s]\n", value.MIMEType)
		default:
			data, err := json.Marshal(content)
			if err == nil {
				out.WriteString(string(data) + "\n")
			}
		}
	}
	if result.StructuredContent != nil {
		data, err := json.Marshal(result.StructuredContent)
		if err == nil {
			out.WriteString(string(data) + "\n")
		}
	}
	return out.String()
}

func boundMCPOutput(text string) string {
	body, _, _, truncated := web.Paginate(text, 1, maxMCPModelOutputLines, maxMCPModelOutputBytes)
	if truncated {
		return body + "\n[output limited; request next_offset for more]"
	}
	return body
}

type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for name, value := range t.headers {
		req.Header.Set(name, value)
	}
	return t.base.RoundTrip(req)
}
