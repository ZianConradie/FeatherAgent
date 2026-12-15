package deployment

import (
	"context"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/usage"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func testBinary(t *testing.T) string {
	t.Helper()
	root, e := filepath.Abs(filepath.Join("..", ".."))
	if e != nil {
		t.Fatal(e)
	}
	out := filepath.Join(t.TempDir(), "featheragent-test")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", out, "./cmd/featheragent")
	cmd.Dir = root
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("build helper: %v: %s", e, b)
	}
	return out
}
func TestManagerStartDuplicateStatusStopRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows lifecycle qualification pending")
	}
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root+"/config")
	m := &Manager{Dir: filepath.Join(root, "gateway"), Executable: testBinary(t), StartTimeout: 10 * time.Second}
	ctx := context.Background()
	first, e := m.Start(ctx)
	if e != nil {
		t.Fatal(e)
	}
	second, e := m.Start(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if first.PID != second.PID || first.Token != second.Token {
		t.Fatal("duplicate process started")
	}
	status, e := m.Status()
	if e != nil || !status.Running {
		t.Fatalf("status %+v %v", status, e)
	}
	if e = m.Stop(ctx); e != nil {
		t.Fatal(e)
	}
	status, e = m.Status()
	if e != nil || status.Running {
		t.Fatalf("still running %+v %v", status, e)
	}
	third, e := m.Restart(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if third.Token == first.Token {
		t.Fatal("restart reused credentials")
	}
	if e = m.Stop(ctx); e != nil {
		t.Fatal(e)
	}
}
func TestStaleAndInvalidConnectionInfo(t *testing.T) {
	m := &Manager{Dir: t.TempDir()}
	if e := m.ensure(); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Status(); e != nil {
		t.Fatal(e)
	}
	p, _, _ := m.paths()
	if e := os.WriteFile(p, []byte(`{"pid":23,"url":"http://8.8.8.8:80","token":"x","protocol":"v1"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Connection(); e == nil {
		t.Fatal("invalid metadata accepted")
	}
}
func TestConnectionCredentialPermissions(t *testing.T) {
	m := &Manager{Dir: t.TempDir()}
	if e := m.ensure(); e != nil {
		t.Fatal(e)
	}
	i := Info{PID: 1, URL: "http://127.0.0.1:1234", Token: "01234567890123456789012345678901", Protocol: "v1", Started: time.Now()}
	if e := m.write(i); e != nil {
		t.Fatal(e)
	}
	p, _, _ := m.paths()
	st, e := os.Stat(p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.load(); e != nil {
		t.Fatalf("valid credential file rejected: %v", e)
	}
	if runtime.GOOS != "windows" {
		if st.Mode().Perm() != 0600 {
			t.Fatalf("credential mode %o", st.Mode().Perm())
		}
		if e = os.Chmod(p, 0644); e != nil {
			t.Fatal(e)
		}
		if _, e = m.load(); e == nil {
			t.Fatal("broad credential file permissions were accepted")
		}
	}
}

type clientlessProvider struct{}

func (clientlessProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	ev := make(chan agent.StreamEvent, 2)
	er := make(chan error)
	ev <- agent.StreamEvent{TextDelta: "completed without client"}
	ev <- agent.StreamEvent{Finish: true}
	close(ev)
	close(er)
	return ev, er
}
func TestGatewayClientlessExecutionAndNetworkRecovery(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root)
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	gw, e := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(filepath.Join(root, "usage"))})
	if e != nil {
		t.Fatal(e)
	}
	defer gw.Shutdown()
	rt, e := gw.Create(context.Background(), root)
	if e != nil {
		t.Fatal(e)
	}
	rt.Agent.Provider = clientlessProvider{}
	token, _ := transport.GenerateToken()
	srv, e := transport.NewServer(client.NewGatewayAdapter(gw, store), token)
	if e != nil {
		t.Fatal(e)
	}
	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()
	n := transport.NewNetworkClient(httpSrv.URL, token)
	turn, e := n.Start(context.Background(), rt.Session.ID, "go")
	if e != nil {
		t.Fatal(e)
	}
	for range turn.Events {
	}
	result := <-turn.Result
	if result.Err != nil || result.Text == "" {
		t.Fatalf("result %+v", result)
	}
	sub, e := n.Subscribe(context.Background(), rt.Session.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer sub.Close()
	if sub.Snapshot.Session.ID != rt.Session.ID {
		t.Fatal("session not recovered")
	}
}

func TestManagerConcurrentStartSerializes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root+"/config")
	m := &Manager{Dir: filepath.Join(root, "gateway"), Executable: testBinary(t), StartTimeout: 10 * time.Second}
	var wg sync.WaitGroup
	results := make(chan Info, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); v, e := m.Start(context.Background()); results <- v; errs <- e }()
	}
	wg.Wait()
	close(results)
	close(errs)
	var pid int
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	for v := range results {
		if pid != 0 && pid != v.PID {
			t.Fatalf("two pids %d and %d", pid, v.PID)
		}
		pid = v.PID
	}
	if e := m.Stop(context.Background()); e != nil {
		t.Fatal(e)
	}
}
