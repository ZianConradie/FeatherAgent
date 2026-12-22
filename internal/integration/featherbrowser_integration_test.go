package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	fb "github.com/featheragent/featheragent/internal/featherbrowser"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/tools"
)

type fbIntegrationProvider struct {
	name string

	mu      sync.Mutex
	calls   []fb.ProviderRequest
	block   chan struct{}
	entered chan struct{}
}

func (p *fbIntegrationProvider) Name() string {
	if p.name != "" {
		return p.name
	}
	return "local"
}
func (p *fbIntegrationProvider) Categories() []string { return []string{"general"} }
func (p *fbIntegrationProvider) Search(ctx context.Context, request fb.ProviderRequest) (fb.ProviderResponse, error) {
	if err := ctx.Err(); err != nil {
		return fb.ProviderResponse{}, err
	}
	p.mu.Lock()
	p.calls = append(p.calls, request)
	block, entered := p.block, p.entered
	p.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-ctx.Done():
			return fb.ProviderResponse{}, ctx.Err()
		case <-block:
		}
	}
	return fb.ProviderResponse{Results: []fb.ProviderResult{{
		Title:       "Local Result",
		URL:         "https://example.org/local",
		Description: "local   snippet",
	}}}, nil
}
func (p *fbIntegrationProvider) lastRequest() fb.ProviderRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) == 0 {
		return fb.ProviderRequest{}
	}
	return p.calls[len(p.calls)-1]
}
func (p *fbIntegrationProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

type fbScriptStep func(agent.Request) *agent.ToolCall

type fbScriptProvider struct {
	mu       sync.Mutex
	steps    []fbScriptStep
	requests []agent.Request
}

func (p *fbScriptProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	index := len(p.requests)
	p.requests = append(p.requests, request)
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	var call *agent.ToolCall
	if index < len(p.steps) && p.steps[index] != nil {
		call = p.steps[index](request)
	}
	if call != nil {
		out <- agent.StreamEvent{ToolCall: call}
	} else {
		out <- agent.StreamEvent{TextDelta: "complete"}
	}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}
func (p *fbScriptProvider) recorded() []agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.Request(nil), p.requests...)
}

func fbToolCall(id, name, args string) *agent.ToolCall {
	return &agent.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
}

func fbToolMessages(request agent.Request) map[string]string {
	out := map[string]string{}
	for _, message := range request.Messages {
		if message.Role == "tool" {
			out[message.ToolCallID] = message.Content
		}
	}
	return out
}

func fbLastToolMessage(request agent.Request, id string) string {
	messages := fbToolMessages(request)
	return messages[id]
}

func newFBIntegrationRuntime(t *testing.T, mode permissions.Mode, mutate func(*fb.Config), optionMutate func(*tools.FeatherBrowserOptions), providers []fb.SearchProvider) (*agent.Runtime, *tools.FeatherBrowserTools) {
	t.Helper()
	cfg := fb.DefaultConfig()
	cfg.Security.AllowPrivateNetwork = true
	cfg.Cache.Dir = t.TempDir()
	if mutate != nil {
		mutate(&cfg)
	}
	var (
		client *fb.Client
		err    error
	)
	if providers != nil {
		client, err = fb.NewWithSearchProviders(cfg, providers)
	} else {
		client, err = fb.New(cfg)
	}
	if err != nil {
		t.Fatalf("embedded client: %v", err)
	}
	opts := tools.FeatherBrowserOptions{DataDir: t.TempDir(), Client: client}
	if optionMutate != nil {
		optionMutate(&opts)
	}
	fbTools, err := tools.NewFeatherBrowserTools(opts)
	if err != nil {
		_ = client.Close()
		t.Fatalf("embedded tools: %v", err)
	}
	t.Cleanup(func() {
		_ = fbTools.Close()
		_ = client.Close()
	})
	work := t.TempDir()
	registry, fs, _, err := tools.NewSystemRegistry(work)
	if err != nil {
		t.Fatal(err)
	}
	skillManager, err := skills.NewManager(work)
	if err != nil {
		t.Fatal(err)
	}
	if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{
		FS: fs, WorkDir: work, Skills: skillManager, Browser: fbTools,
	}); err != nil {
		t.Fatal(err)
	}
	return &agent.Runtime{Registry: registry, Authorizer: permissions.New(mode)}, fbTools
}

func fbIntegrationServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var linkedHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			io.WriteString(w, `<!doctype html><html><head><title>Crawl Root</title></head><body><main><h1>Crawl Root</h1><p>Crawl root marker content.</p><a href="/article">Article</a></main></body></html>`)
		case "/article":
			io.WriteString(w, `<!doctype html><html><head><title>Local Article</title><meta name="author" content="Ada Writer"></head>
<body><nav>Home Pricing Login</nav><div class="cookie-banner">Accept cookies</div>
<main><article><h1>Local Article</h1><p>Useful extraction marker about deterministic parsing.</p>
<h2>Details</h2><p>Second section details marker.</p><ul><li>One</li><li>Two</li></ul></article></main>
<aside>Related posts noise</aside><footer>Footer noise</footer><script>bad()</script></body></html>`)
		case "/embedded":
			io.WriteString(w, `<!doctype html><html><head><title>Embedded Page</title></head><body><main><p>Embedded browse marker.</p><a href="/linked">Linked</a></main></body></html>`)
		case "/p":
			io.WriteString(w, `<!doctype html><html><head><title>Click Page</title></head><body><main><p>Click source page.</p><a href="/linked">Next</a></main></body></html>`)
		case "/linked":
			linkedHits.Add(1)
			io.WriteString(w, `<!doctype html><html><head><title>Linked Page</title></head><body><main><p>Linked destination marker.</p></main></body></html>`)
		case "/doc.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			data, err := os.ReadFile(filepath.Join("..", "tools", "testdata", "sample.pdf"))
			if err != nil {
				t.Errorf("read PDF fixture: %v", err)
				http.Error(w, "fixture missing", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, &linkedHits
}

func fbRunTurn(t *testing.T, runtime *agent.Runtime, ctx context.Context, input string) ([]agent.Event, agent.Result) {
	t.Helper()
	events, results := runtime.Run(ctx, input)
	var captured []agent.Event
	for event := range events {
		captured = append(captured, event)
	}
	result := <-results
	return captured, result
}

func TestFeatherBrowserIntegrationThroughAgentRuntime(t *testing.T) {
	server, _ := fbIntegrationServer(t)
	provider := &fbIntegrationProvider{}
	runtime, _ := newFBIntegrationRuntime(t, permissions.ModePlan, nil, nil, []fb.SearchProvider{provider})
	script := &fbScriptProvider{}
	var docID, revision string
	var parseErr error
	script.steps = []fbScriptStep{
		func(agent.Request) *agent.ToolCall {
			return fbToolCall("search", "web_search", `{"query":"Go context cancellation","mode":"selected","providers":["local"],"max_results":3}`)
		},
		func(agent.Request) *agent.ToolCall {
			return fbToolCall("extract", "web_extract", fmt.Sprintf(`{"url":%q,"max_chars":4000,"response_format":"json"}`, server.URL+"/article"))
		},
		func(request agent.Request) *agent.ToolCall {
			var response fb.ExtractResponse
			parseErr = json.Unmarshal([]byte(fbLastToolMessage(request, "extract")), &response)
			docID, revision = response.DocumentID, response.Revision
			return fbToolCall("pdf", "web_extract", fmt.Sprintf(`{"url":%q,"response_format":"json","max_chars":20000}`, server.URL+"/doc.pdf"))
		},
		func(agent.Request) *agent.ToolCall {
			return fbToolCall("browse", "web_browse", fmt.Sprintf(`{"url":%q,"response_format":"json","max_chars":1000}`, server.URL+"/embedded"))
		},
		func(agent.Request) *agent.ToolCall {
			return fbToolCall("crawl", "web_crawl", fmt.Sprintf(`{"action":"run","url":%q,"scope":"domain","max_depth":0,"max_pages":2,"delay":"0s","disable_sitemaps":true,"response_format":"json"}`, server.URL+"/"))
		},
		func(agent.Request) *agent.ToolCall {
			return fbToolCall("recall", "web_recall", fmt.Sprintf(`{"action":"recall","document_id":%q,"revision":%q,"max_chars":4000}`, docID, revision))
		},
		func(agent.Request) *agent.ToolCall {
			return fbToolCall("caps", "web_capabilities", `{}`)
		},
	}
	runtime.Provider = script
	events, result := fbRunTurn(t, runtime, context.Background(), "research the local fixtures")
	if result.Err != nil {
		t.Fatalf("turn error: %v", result.Err)
	}
	if parseErr != nil {
		t.Fatalf("extract output not JSON: %v", parseErr)
	}
	if docID == "" || revision == "" {
		t.Fatalf("missing extraction provenance: %q %q", docID, revision)
	}
	if provider.callCount() != 1 || provider.lastRequest().Query != "Go context cancellation" || provider.lastRequest().MaxResults != 3 {
		t.Fatalf("search provider request = %+v (calls=%d)", provider.lastRequest(), provider.callCount())
	}
	requests := script.recorded()
	if len(requests) != 8 {
		t.Fatalf("provider rounds = %d, want 8", len(requests))
	}
	final := fbToolMessages(requests[len(requests)-1])
	for _, want := range []string{"query: Go context cancellation", "sources: local", "Local Result", "https://example.org/local", "cache: miss"} {
		if !strings.Contains(final["search"], want) {
			t.Errorf("search output missing %q:\n%s", want, final["search"])
		}
	}
	var extracted fb.ExtractResponse
	if err := json.Unmarshal([]byte(final["extract"]), &extracted); err != nil {
		t.Fatalf("extract response JSON: %v", err)
	}
	if extracted.Title != "Local Article" || extracted.Author != "Ada Writer" || !strings.Contains(extracted.Content, "Useful extraction marker") || extracted.DocumentID != docID || extracted.Revision != revision {
		t.Fatalf("extracted response = %+v", extracted)
	}
	for _, noise := range []string{"Accept cookies", "Related posts noise", "Footer noise", "Home Pricing Login"} {
		if strings.Contains(extracted.Content, noise) {
			t.Errorf("extracted content retained noise %q", noise)
		}
	}
	var pdf fb.ExtractResponse
	if err := json.Unmarshal([]byte(final["pdf"]), &pdf); err != nil {
		t.Fatalf("PDF response JSON: %v", err)
	}
	if pdf.SourceFormat != "pdf" || !strings.Contains(pdf.Content, "This PDF document tests local text extraction.") {
		t.Fatalf("PDF extraction = %+v", pdf)
	}
	var browsed struct {
		Session   string `json:"session"`
		Ephemeral bool   `json:"ephemeral"`
		Title     string `json:"title"`
		Text      string `json:"text"`
		Elements  []struct {
			Role string `json:"role"`
		} `json:"elements"`
	}
	if err := json.Unmarshal([]byte(final["browse"]), &browsed); err != nil {
		t.Fatalf("browse output JSON: %v\n%s", err, final["browse"])
	}
	if !browsed.Ephemeral || browsed.Title != "Embedded Page" || !strings.Contains(browsed.Text, "Embedded browse marker.") || len(browsed.Elements) == 0 || browsed.Elements[0].Role != "link" {
		t.Fatalf("browse response = %+v", browsed)
	}
	if !strings.Contains(final["recall"], "untrusted_content: true") {
		t.Fatalf("recall output missing untrusted content marker:\n%s", final["recall"])
	}
	var crawl struct {
		JobID  string           `json:"job_id"`
		Result fb.CrawlResponse `json:"result"`
	}
	if err := json.Unmarshal([]byte(final["crawl"]), &crawl); err != nil {
		t.Fatalf("crawl JSON: %v", err)
	}
	if crawl.Result.State != "completed" || len(crawl.Result.Index) == 0 || crawl.Result.Index[0].Title != "Crawl Root" {
		t.Fatalf("crawl result = %+v", crawl)
	}
	if !strings.Contains(final["recall"], "Useful extraction marker") || !strings.Contains(final["recall"], "untrusted_content: true") || !strings.Contains(final["recall"], "document_id: "+docID) {
		t.Fatalf("recall output:\n%s", final["recall"])
	}
	var caps map[string]any
	if err := json.Unmarshal([]byte(final["caps"]), &caps); err != nil {
		t.Fatalf("capabilities JSON: %v", err)
	}
	upstream, _ := caps["upstream"].(map[string]any)
	if caps["available"] != true || upstream["name"] != "FeatherBrowser" || upstream["embedded"] != true {
		t.Fatalf("capabilities = %s", final["caps"])
	}
	artifacts := 0
	for _, event := range events {
		if event.Type == agent.EventToolArtifact {
			artifacts++
		}
		if event.Type == agent.EventToolFailed {
			t.Errorf("unexpected tool failure: %s %v", event.ToolName, event.Err)
		}
	}
	if artifacts == 0 {
		t.Fatal("no tool artifacts emitted through runtime")
	}
}

func TestFeatherBrowserPermissionEnforcementThroughAgentRuntime(t *testing.T) {
	for _, mode := range []permissions.Mode{permissions.ModePlan, permissions.ModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			server, linkedHits := fbIntegrationServer(t)
			runtime, _ := newFBIntegrationRuntime(t, mode, nil, nil, nil)
			script := &fbScriptProvider{}
			script.steps = []fbScriptStep{
				func(agent.Request) *agent.ToolCall {
					return fbToolCall("open", "web_browse", fmt.Sprintf(`{"url":%q,"session":"work","response_format":"json"}`, server.URL+"/p"))
				},
				func(request agent.Request) *agent.ToolCall {
					var output struct {
						Elements []struct {
							ID string `json:"id"`
						} `json:"elements"`
					}
					_ = json.Unmarshal([]byte(fbLastToolMessage(request, "open")), &output)
					ref := "missing"
					if len(output.Elements) > 0 {
						ref = output.Elements[0].ID
					}
					return fbToolCall("click", "web_browse", fmt.Sprintf(`{"session":"work","response_format":"json","actions":[{"type":"click","ref":%q}]}`, ref))
				},
				func(agent.Request) *agent.ToolCall {
					return fbToolCall("clear", "web_recall", `{"action":"clear","authorized":true}`)
				},
				func(agent.Request) *agent.ToolCall {
					return fbToolCall("extract", "web_extract", fmt.Sprintf(`{"url":%q}`, server.URL+"/article"))
				},
			}
			runtime.Provider = script
			events, result := fbRunTurn(t, runtime, context.Background(), "attempt side effects then extract")
			if result.Err != nil {
				t.Fatalf("turn error: %v", result.Err)
			}
			requests := script.recorded()
			final := fbToolMessages(requests[len(requests)-1])
			if !strings.Contains(final["click"], "permission denied") {
				t.Fatalf("click was not denied by %s mode:\n%s", mode, final["click"])
			}
			if !strings.Contains(final["clear"], "permission denied") {
				t.Fatalf("clear was not denied by %s mode:\n%s", mode, final["clear"])
			}
			if !strings.Contains(final["extract"], "Useful extraction marker") || !strings.Contains(final["extract"], "untrusted_content: true") {
				t.Fatalf("safe extraction did not run:\n%s", final["extract"])
			}
			if linkedHits.Load() != 0 {
				t.Fatalf("denied click reached destination server (%d hits)", linkedHits.Load())
			}
			denied := 0
			for _, event := range events {
				if event.Type == agent.EventPermissionDone && strings.Contains(string(event.Data), `"allowed":false`) {
					denied++
				}
			}
			if denied < 2 {
				t.Fatalf("permission denied events = %d, want at least 2", denied)
			}
		})
	}
}

func TestFeatherBrowserCancellationThroughAgentRuntime(t *testing.T) {
	provider := &fbIntegrationProvider{block: make(chan struct{}), entered: make(chan struct{}, 1)}
	runtime, _ := newFBIntegrationRuntime(t, permissions.ModePlan, nil, nil, []fb.SearchProvider{provider})
	script := &fbScriptProvider{steps: []fbScriptStep{
		func(agent.Request) *agent.ToolCall {
			return fbToolCall("slow", "web_search", `{"query":"slow query","mode":"selected","providers":["local"]}`)
		},
	}}
	runtime.Provider = script
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, results := runtime.Run(ctx, "cancel this search")
	done := make(chan agent.Result, 1)
	go func() {
		for range events {
		}
		done <- <-results
	}()
	select {
	case <-provider.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("search provider did not start")
	}
	cancel()
	select {
	case result := <-done:
		if !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("cancelled turn error = %v", result.Err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled tool call did not return")
	}
}

func TestFeatherBrowserUnavailableAndConcurrentThroughAgentRuntime(t *testing.T) {
	t.Run("browser unavailable", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing-chromium")
		runtime, _ := newFBIntegrationRuntime(t, permissions.ModePlan, func(c *fb.Config) {
			c.Browser.Engine = "http"
		}, func(opts *tools.FeatherBrowserOptions) {
			opts.Executable = missing
		}, nil)
		script := &fbScriptProvider{steps: []fbScriptStep{
			func(agent.Request) *agent.ToolCall {
				return fbToolCall("browse", "web_browse", `{"url":"https://example.com","engine":"chromium"}`)
			},
			func(agent.Request) *agent.ToolCall {
				return fbToolCall("caps", "web_capabilities", `{}`)
			},
		}}
		runtime.Provider = script
		events, result := fbRunTurn(t, runtime, context.Background(), "try chromium then capabilities")
		if result.Err != nil {
			t.Fatalf("turn error: %v", result.Err)
		}
		final := fbToolMessages(script.recorded()[2])
		if !strings.Contains(final["browse"], "BROWSER_UNAVAILABLE") {
			t.Fatalf("missing Chromium error = %s", final["browse"])
		}
		if !strings.Contains(final["caps"], `"chromium":false`) || !strings.Contains(final["caps"], `"http":true`) {
			t.Fatalf("capabilities did not report browser availability: %s", final["caps"])
		}
		failed := 0
		for _, event := range events {
			if event.Type == agent.EventToolFailed && event.ToolName == "web_browse" {
				failed++
			}
		}
		if failed != 1 {
			t.Fatalf("browser failure events = %d, want 1", failed)
		}
	})

	t.Run("concurrent tool calls", func(t *testing.T) {
		server, _ := fbIntegrationServer(t)
		provider := &fbIntegrationProvider{}
		_, fbTools := newFBIntegrationRuntime(t, permissions.ModePlan, nil, nil, []fb.SearchProvider{provider})
		work := t.TempDir()
		skillManager, err := skills.NewManager(work)
		if err != nil {
			t.Fatal(err)
		}
		registry, fs, _, err := tools.NewSystemRegistry(work)
		if err != nil {
			t.Fatal(err)
		}
		if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{FS: fs, WorkDir: work, Skills: skillManager, Browser: fbTools}); err != nil {
			t.Fatal(err)
		}
		searchTool, _ := registry.Get("web_search")
		extractTool, _ := registry.Get("web_extract")
		browseTool, _ := registry.Get("web_browse")
		capTool, _ := registry.Get("web_capabilities")

		var wg sync.WaitGroup
		errs := make(chan error, 12)
		for i := 0; i < 4; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				out, err := searchTool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"query":"concurrent-%d","mode":"selected","providers":["local"],"max_results":2}`, i)))
				if err == nil && !strings.Contains(out, "sources: local") {
					err = fmt.Errorf("search output missing attribution: %s", out)
				}
				if err != nil {
					errs <- err
				}
			}()
		}
		for i := 0; i < 4; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				out, err := extractTool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"url":%q,"max_chars":2000}`, fmt.Sprintf("%s/article?worker=%d", server.URL, i))))
				if err == nil && !strings.Contains(out, "Useful extraction marker") {
					err = fmt.Errorf("extract output missing content")
				}
				if err != nil {
					errs <- err
				}
			}()
		}
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				out, err := browseTool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"url":%q,"max_chars":1000}`, server.URL+"/embedded")))
				if err == nil && !strings.Contains(out, "Embedded browse marker.") {
					err = fmt.Errorf("browse output missing content")
				}
				if err != nil {
					errs <- err
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := capTool.Execute(context.Background(), json.RawMessage(`{}`))
			if err == nil && !strings.Contains(out, `"available":true`) {
				err = fmt.Errorf("capabilities unavailable: %s", out)
			}
			if err != nil {
				errs <- err
			}
		}()
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent tool error: %v", err)
		}
		if provider.callCount() != 4 {
			t.Fatalf("provider calls = %d, want 4", provider.callCount())
		}
	})
}
