// Package gatewayenv starts an isolated real gateway, HTTP transport, session
// store and scripted provider using temporary session/config/usage directories.
// It is shared by the interactive harness and deterministic regression tests so
// both exercise the real client/TUI lifecycle without paid provider calls.
package gatewayenv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/harness/scripted"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/usage"
)

// Options configures an isolated gateway environment.
type Options struct {
	// Root is an optional temporary root directory. When empty a directory is
	// created and removed on Close.
	Root string
	// WorkingDir is the session working directory. When empty a temporary
	// workspace is created with a harmless notes.txt file.
	WorkingDir string
	// MaxPanes optionally writes max_panes into the isolated config.
	MaxPanes int

	// Respond enables the configurable scripted provider. When nil the
	// existing deterministic mock provider remains installed.
	Respond scripted.RespondFunc
	// AttachMCP installs a real mcp.Manager with an in-memory echo integration
	// named "statusdemo" so scripted load_tool rounds exercise MCP status.
	AttachMCP bool
	// RetryBase overrides the runtime's transient retry delay.
	RetryBase time.Duration
}

// Env owns an isolated gateway, transport server and temporary directories.
type Env struct {
	TempDir        string
	ConfigHome     string
	SessionDir     string
	UsageFile      string
	Workspace      string
	SessionID      string
	URL            string
	Token          string
	Gateway        *gateway.Gateway
	Store          *sessions.Store
	Provider       *scripted.Provider
	MCP            *mcp.Manager
	cleanupRoot    bool
	prevConfigHome string
	hadConfigHome  bool
	server         *http.Server
	listener       net.Listener
	closeOnce      sync.Once
	closeErr       error
}

// Start creates the isolated environment and starts the real HTTP transport.
func Start(opts Options) (*Env, error) {
	root := opts.Root
	cleanupRoot := false
	if root == "" {
		var err error
		root, err = os.MkdirTemp("", "featheragent-harness-")
		if err != nil {
			return nil, err
		}
		cleanupRoot = true
	}
	env := &Env{TempDir: root, cleanupRoot: cleanupRoot}
	fail := func(err error) (*Env, error) {
		_ = env.Close()
		return nil, err
	}

	env.ConfigHome = filepath.Join(root, "config-home")
	env.SessionDir = filepath.Join(root, "sessions")
	env.UsageFile = filepath.Join(root, "usage.jsonl")
	configDir := filepath.Join(env.ConfigHome, "featheragent")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte(isolatedConfig(opts.MaxPanes)), 0600); err != nil {
		return fail(err)
	}
	prevHome, hadHome := os.LookupEnv("FEATHERAGENT_CONFIG_HOME")
	env.prevConfigHome, env.hadConfigHome = prevHome, hadHome
	if err := os.Setenv("FEATHERAGENT_CONFIG_HOME", env.ConfigHome); err != nil {
		return fail(err)
	}

	if opts.WorkingDir != "" {
		env.Workspace = opts.WorkingDir
	} else {
		env.Workspace = filepath.Join(root, "workspace")
		if err := os.MkdirAll(env.Workspace, 0700); err != nil {
			return fail(err)
		}
		if err := os.WriteFile(filepath.Join(env.Workspace, "notes.txt"), []byte("isolated workspace notes\n"), 0600); err != nil {
			return fail(err)
		}
	}

	env.Store = sessions.NewStore(env.SessionDir)
	if err := os.MkdirAll(env.SessionDir, 0700); err != nil {
		return fail(err)
	}
	usageStore := usage.NewStore(env.UsageFile)
	gw, err := gateway.New(gateway.Options{
		Store:       env.Store,
		UsageStore:  usageStore,
		Live:        false,
		Interactive: true,
	})
	if err != nil {
		return fail(err)
	}
	env.Gateway = gw
	rt, err := gw.Create(context.Background(), env.Workspace)
	if err != nil {
		return fail(err)
	}
	env.SessionID = rt.Session.ID

	if opts.AttachMCP {
		manager, err := attachStatusMCP(rt)
		if err != nil {
			return fail(err)
		}
		env.MCP = manager
	}
	if opts.Respond != nil {
		env.Provider = scripted.New(opts.Respond)
		tracker, _ := rt.Agent.Usage.(*usage.Tracker)
		counter, _ := rt.Agent.Tokens.(*tokens.Counter)
		rt.Agent.Provider = &usage.Provider{Inner: env.Provider, Tracker: tracker, Counter: counter, Category: "main"}
		rt.Agent.SideProvider = &usage.Provider{Inner: env.Provider, Tracker: tracker, Counter: counter, Category: "btw"}
		if opts.RetryBase > 0 {
			rt.Agent.RetryBase = opts.RetryBase
		}
	}

	token, err := randomToken()
	if err != nil {
		return fail(fmt.Errorf("generate harness token: %w", err))
	}
	env.Token = token
	handler, err := transport.NewServer(client.NewGatewayAdapter(gw, env.Store), token)
	if err != nil {
		return fail(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fail(err)
	}
	env.listener = listener
	env.URL = "http://" + listener.Addr().String()
	env.server = &http.Server{
		Handler:           handler.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		_ = env.server.Serve(listener)
	}()
	return env, nil
}

// Close shuts down the transport and gateway, restores the config environment
// and removes temporary directories owned by the environment.
func (e *Env) Close() error {
	if e == nil {
		return nil
	}
	e.closeOnce.Do(func() {
		var errs []error
		if e.server != nil {
			// Close connections immediately; the isolated client subscriptions are
			// torn down with the gateway and should not hold cleanup open.
			if err := e.server.Close(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs = append(errs, err)
			}
		}
		if e.listener != nil {
			_ = e.listener.Close()
		}
		if e.MCP != nil {
			e.MCP.Close()
		}
		if e.Gateway != nil {
			if err := e.Gateway.Shutdown(); err != nil {
				errs = append(errs, err)
			}
		}
		if e.hadConfigHome {
			_ = os.Setenv("FEATHERAGENT_CONFIG_HOME", e.prevConfigHome)
		} else {
			_ = os.Unsetenv("FEATHERAGENT_CONFIG_HOME")
		}
		if e.cleanupRoot && e.TempDir != "" {
			_ = os.RemoveAll(e.TempDir)
		}
		e.closeErr = errors.Join(errs...)
	})
	return e.closeErr
}

// NewAPI returns a real HTTP transport client connected to this environment.
func (e *Env) NewAPI() client.API {
	return transport.NewNetworkClient(e.URL, e.Token)
}

func isolatedConfig(maxPanes int) string {
	cfg := "permissions:\n  mode: bypass\n"
	if maxPanes > 0 {
		cfg += fmt.Sprintf("max_panes: %d\n", maxPanes)
	}
	return cfg
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func attachStatusMCP(rt *sessions.Runtime) (*mcp.Manager, error) {
	registry := rt.Agent.Registry
	if registry == nil {
		return nil, errors.New("runtime registry is required for MCP scenario")
	}
	defs := map[string]config.Integration{
		"statusdemo": {
			Description: "isolated status harness MCP integration",
			Transport:   "http",
			URL:         "http://127.0.0.1:1/mcp",
		},
	}
	manager := mcp.NewManager(defs, registry, mcp.ManagerOptions{
		Registry: registry,
		Connect:  connectMockMCP,
	})
	rt.Agent.MCP = manager
	rt.Agent.OnTurnEnd = manager.EndTurn
	prevClose := rt.Agent.Close
	rt.Agent.Close = func() error {
		manager.Close()
		if prevClose != nil {
			return prevClose()
		}
		return nil
	}
	return manager, nil
}

func connectMockMCP(ctx context.Context, _ config.Integration) (*sdk.ClientSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	server := sdk.NewServer(&sdk.Implementation{Name: "statusdemo", Version: "1.0"}, nil)
	type echoArgs struct {
		Message string `json:"message"`
	}
	sdk.AddTool(server, &sdk.Tool{
		Name:        "echo",
		Description: "Echo a message through the isolated status MCP server",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"message": map[string]any{"type": "string"},
			},
			"required": []string{"message"},
		},
	}, func(_ context.Context, _ *sdk.CallToolRequest, args echoArgs) (*sdk.CallToolResult, any, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "mcp echo: " + args.Message}}}, nil, nil
	})
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	go func() {
		_, _ = server.Connect(context.Background(), serverTransport, nil)
	}()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "statusdemo-client", Version: "1.0"}, nil).Connect(context.Background(), clientTransport, nil)
	if err != nil {
		return nil, err
	}
	return session, nil
}

// Ensure agent is referenced for documentation clarity of the scripted provider
// contract used by the environment.
var _ agent.Provider = (*scripted.Provider)(nil)
