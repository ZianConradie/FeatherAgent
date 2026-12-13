package deployment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/usage"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func serveRuntime(addr, token string) error {
	if len(token) < 32 {
		return errors.New("invalid internal gateway token")
	}
	if !isLoopbackAddress(addr) {
		return errors.New("gateway must bind to loopback")
	}
	store, e := sessions.DefaultStore()
	if e != nil {
		return e
	}
	us, e := usage.DefaultStore()
	if e != nil {
		return e
	}
	gw, e := gateway.New(gateway.Options{Store: store, UsageStore: us, Live: true, Interactive: true})
	if e != nil {
		return e
	}
	defer gw.Shutdown()
	api := client.NewGatewayAdapter(gw, store)
	srv, e := transport.NewServer(api, token)
	if e != nil {
		return e
	}
	ln, e := srv.Listen(addr)
	if e != nil {
		return e
	}
	defer ln.Close()
	httpSrv := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- httpSrv.Serve(ln) }()
	select {
	case <-ctx.Done():
		cleanupIdentity := filepath.Join(os.TempDir(), fmt.Sprintf("featheragent-gateway-%d.identity", os.Getpid()))
		defer os.Remove(cleanupIdentity)
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdown)
		return gw.Shutdown()
	case e := <-done:
		if e == http.ErrServerClosed {
			return nil
		}
		return e
	}
}

func isLoopbackAddress(addr string) bool {
	host, _, e := net.SplitHostPort(addr)
	if e != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
func RunGateway(addr, token string) error { return serveRuntime(addr, token) }

func RunGatewayGenerated() error {
	m, e := New()
	if e != nil {
		return e
	}
	if e = m.ensure(); e != nil {
		return e
	}
	token, e := randomToken()
	if e != nil {
		return e
	}
	addr := "127.0.0.1:8765"
	info := Info{PID: os.Getpid(), URL: "http://" + addr, Token: token, Started: time.Now().UTC(), Protocol: transport.Version}
	if e = m.write(info); e != nil {
		return e
	}
	identity := filepath.Join(os.TempDir(), fmt.Sprintf("featheragent-gateway-%d.identity", os.Getpid()))
	if e = os.WriteFile(identity, []byte(token), 0600); e != nil {
		return e
	}
	defer os.Remove(identity)
	defer func() { p, _, _ := m.paths(); _ = os.Remove(p) }()
	return serveRuntime(addr, token)
}
func randomToken() (string, error) {
	b := make([]byte, 32)
	_, e := rand.Read(b)
	return hex.EncodeToString(b), e
}
