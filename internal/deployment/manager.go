// Package deployment manages an authenticated per-user local gateway process.
package deployment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/transport"
)

var (
	// ErrGatewayNotRunning means there is no live gateway to connect to, so a
	// client may start one.
	ErrGatewayNotRunning = errors.New("local gateway is not running")
	// ErrGatewayIncompatible means a live gateway answered with a different
	// protocol or compatibility level. It must not be replaced automatically.
	ErrGatewayIncompatible = errors.New("running gateway is incompatible with this client")
	// ErrGatewayUnavailable means a live gateway process exists but could not
	// complete the compatibility handshake. It may still be doing useful work.
	ErrGatewayUnavailable = errors.New("running gateway is unavailable")
)

type Info struct {
	PID      int       `json:"pid"`
	URL      string    `json:"url"`
	Token    string    `json:"token"`
	Started  time.Time `json:"started"`
	Protocol string    `json:"protocol"`
}
type Status struct {
	Running bool
	URL     string
	Started time.Time
	PID     int
}
type Manager struct {
	Dir          string
	Executable   string
	StartTimeout time.Duration
	HTTPClient   *http.Client
	lock         sync.Mutex
}

type processStatus int

const (
	processDead processStatus = iota
	processAlive
	processUnverifiable
)

type processMatchState int

const (
	processMatchConfirmed processMatchState = iota
	processMatchAbsent
	processMatchUnverified
)

var (
	inspectProcess = checkProcess
	// servingGateway marks this process as actually serving an internal gateway.
	// An identity file matching our PID can otherwise be a stale file left by an
	// earlier process whose PID Windows has reused.
	servingGateway atomic.Bool
)

func identityPath(pid int) string {
	return filepath.Join(os.TempDir(), "featheragent-gateway-"+strconv.Itoa(pid)+".identity")
}

func writeIdentityFile(path, token string) error {
	if err := os.WriteFile(path, []byte(token), 0600); err != nil {
		return err
	}
	if err := securePrivateFile(path); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func New() (*Manager, error) {
	d, e := config.UserConfigDir()
	if e != nil {
		return nil, e
	}
	dir := filepath.Join(d, "featheragent", "gateway")
	return &Manager{Dir: dir, StartTimeout: 15 * time.Second}, nil
}
func (m *Manager) paths() (string, string, string) {
	return filepath.Join(m.Dir, "connection.json"), filepath.Join(m.Dir, "gateway.lock"), filepath.Join(m.Dir, "gateway.log")
}
func (m *Manager) ensure() error { return os.MkdirAll(m.Dir, 0700) }
func (m *Manager) load() (Info, error) {
	p, _, _ := m.paths()
	st, se := os.Stat(p)
	if se == nil {
		if err := validateCredentialFile(p, st); err != nil {
			return Info{}, err
		}
	}
	b, e := os.ReadFile(p)
	if e != nil {
		return Info{}, e
	}
	var i Info
	if e = json.Unmarshal(b, &i); e != nil {
		return Info{}, errors.New("gateway connection metadata invalid")
	}
	if i.PID < 1 || i.Token == "" || i.Protocol != "v1" || !loopbackURL(i.URL) {
		return Info{}, errors.New("gateway connection metadata invalid")
	}
	return i, nil
}
func loopbackURL(v string) bool {
	u, e := url.Parse(v)
	return e == nil && u.Scheme == "http" && u.Hostname() != "" && net.ParseIP(u.Hostname()) != nil && net.ParseIP(u.Hostname()).IsLoopback()
}
func (m *Manager) httpClient() *http.Client {
	if m.HTTPClient != nil {
		return m.HTTPClient
	}
	return &http.Client{Timeout: 1200 * time.Millisecond}
}
func (m *Manager) probe(i Info) error {
	req, e := http.NewRequest(http.MethodGet, i.URL+"/v1/hello?version="+url.QueryEscape(transport.Version), nil)
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+i.Token)
	resp, e := m.httpClient().Do(req)
	if e != nil {
		return fmt.Errorf("%w: %v", ErrGatewayUnavailable, e)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: authentication was rejected; the credential file may belong to a different gateway", ErrGatewayUnavailable)
	case http.StatusNotFound:
		return fmt.Errorf("%w: the running gateway does not expose the compatibility handshake and is likely an older build", ErrGatewayIncompatible)
	case http.StatusUpgradeRequired:
		return fmt.Errorf("%w: it speaks a different protocol version", ErrGatewayIncompatible)
	default:
		return fmt.Errorf("%w: compatibility probe returned HTTP %d", ErrGatewayUnavailable, resp.StatusCode)
	}
	var v struct {
		Version string          `json:"version"`
		Result  transport.Hello `json:"result"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if e = json.NewDecoder(resp.Body).Decode(&v); e != nil {
		return fmt.Errorf("%w: compatibility response was not valid JSON", ErrGatewayIncompatible)
	}
	if v.Error != nil {
		return fmt.Errorf("%w: %s", ErrGatewayIncompatible, v.Error.Message)
	}
	if v.Version != transport.Version || v.Result.Protocol != transport.Version {
		return fmt.Errorf("%w: gateway protocol is %q, client protocol is %q", ErrGatewayIncompatible, v.Result.Protocol, transport.Version)
	}
	if v.Result.Compatibility != transport.Compatibility {
		return fmt.Errorf("%w: gateway compatibility level is %d, client expects %d", ErrGatewayIncompatible, v.Result.Compatibility, transport.Compatibility)
	}
	return nil
}
func (m *Manager) Status() (Status, error) {
	i, e := m.load()
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return Status{}, nil
		}
		return Status{}, e
	}
	state, matchErr := processMatches(i)
	switch state {
	case processMatchUnverified:
		return Status{URL: i.URL, Started: i.Started, PID: i.PID}, matchErr
	case processMatchAbsent:
		p, _, _ := m.paths()
		_ = os.Remove(identityPath(i.PID))
		_ = os.Remove(p)
		return Status{}, nil
	}
	if e = m.probe(i); e != nil {
		return Status{Running: true, URL: i.URL, Started: i.Started, PID: i.PID}, e
	}
	return Status{Running: true, URL: i.URL, Started: i.Started, PID: i.PID}, nil
}
func (m *Manager) Start(ctx context.Context) (Info, error) {
	m.lock.Lock()
	defer m.lock.Unlock()
	if e := m.ensure(); e != nil {
		return Info{}, e
	}
	if servingGateway.Load() {
		return Info{}, errors.New("this process is already registered as a gateway")
	}
	_ = os.Remove(identityPath(os.Getpid()))
	unlock, err := m.acquireLock(ctx)
	if err != nil {
		return Info{}, err
	}
	defer unlock()
	if i, e := m.load(); e == nil {
		state, matchErr := processMatches(i)
		switch state {
		case processMatchConfirmed:
			if e := m.probe(i); e == nil {
				return i, nil
			} else {
				return Info{}, fmt.Errorf("refusing to replace a live gateway: %w", e)
			}
		case processMatchUnverified:
			return Info{}, fmt.Errorf("refusing to replace a potentially live gateway: %w", matchErr)
		case processMatchAbsent:
			p, _, _ := m.paths()
			_ = os.Remove(identityPath(i.PID))
			_ = os.Remove(p)
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		p, _, _ := m.paths()
		return Info{}, fmt.Errorf("gateway connection metadata is invalid; inspect %s and remove it only when no gateway is running: %w", p, e)
	}
	exe := m.Executable
	if exe == "" {
		var e error
		exe, e = os.Executable()
		if e != nil {
			return Info{}, e
		}
	}
	tokenBytes := make([]byte, 32)
	if _, e := rand.Read(tokenBytes); e != nil {
		return Info{}, e
	}
	token := hex.EncodeToString(tokenBytes)
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return Info{}, e
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	_, _, logPath := m.paths()
	if st, err := os.Stat(logPath); err == nil && st.Size() > 2<<20 {
		_ = os.Rename(logPath, logPath+".1")
	}
	lf, e := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return Info{}, e
	}
	cmd := exec.Command(exe, "--gateway-internal", "--listen", addr, "--token", token)
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.SysProcAttr = detachedSysProcAttr()
	if e = cmd.Start(); e != nil {
		lf.Close()
		return Info{}, e
	}
	_ = lf.Close()
	identity := identityPath(cmd.Process.Pid)
	if e = writeIdentityFile(identity, token); e != nil {
		_ = killProcess(cmd.Process.Pid)
		return Info{}, e
	}
	go func() { _ = cmd.Wait(); _ = os.Remove(identity) }()
	info := Info{PID: cmd.Process.Pid, URL: "http://" + addr, Token: token, Started: time.Now().UTC(), Protocol: "v1"}
	deadline := time.Now().Add(m.StartTimeout)
	for time.Now().Before(deadline) {
		if e = m.write(info); e == nil && m.probe(info) == nil {
			return info, nil
		}
		if state, _ := processMatches(info); state == processMatchAbsent {
			break
		}
		select {
		case <-ctx.Done():
			if state, _ := processMatches(info); state != processMatchAbsent {
				_ = killProcess(info.PID)
			}
			return Info{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if state, _ := processMatches(info); state != processMatchAbsent {
		_ = killProcess(info.PID)
	}
	return Info{}, errors.New("local gateway did not become ready; inspect the private gateway log")
}
func (m *Manager) write(i Info) error {
	if err := m.ensure(); err != nil {
		return err
	}
	p, _, _ := m.paths()
	b, e := json.Marshal(i)
	if e != nil {
		return e
	}
	tmp := p + ".tmp"
	if e = os.WriteFile(tmp, b, 0600); e != nil {
		return e
	}
	if e = securePrivateFile(tmp); e != nil {
		_ = os.Remove(tmp)
		return e
	}
	return os.Rename(tmp, p)
}
func (m *Manager) Stop(ctx context.Context) error {
	m.lock.Lock()
	defer m.lock.Unlock()
	unlock, le := m.acquireLock(ctx)
	if le != nil {
		return le
	}
	defer unlock()
	i, e := m.load()
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return nil
		}
		return e
	}
	state, matchErr := processMatches(i)
	switch state {
	case processMatchUnverified:
		return fmt.Errorf("refusing to stop or remove a potentially live gateway: %w", matchErr)
	case processMatchAbsent:
		p, _, _ := m.paths()
		_ = os.Remove(identityPath(i.PID))
		return os.Remove(p)
	}
	_ = killProcess(i.PID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, _ = processMatches(i)
		if state == processMatchAbsent {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	state, matchErr = processMatches(i)
	if state != processMatchAbsent {
		if matchErr != nil {
			return fmt.Errorf("gateway process did not stop: %w", matchErr)
		}
		return errors.New("gateway process did not stop")
	}
	_ = os.Remove(identityPath(i.PID))
	p, _, _ := m.paths()
	return os.Remove(p)
}
func (m *Manager) Restart(ctx context.Context) (Info, error) {
	if e := m.Stop(ctx); e != nil {
		return Info{}, e
	}
	return m.Start(ctx)
}
func (m *Manager) Connection() (Info, error) {
	i, e := m.load()
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return Info{}, fmt.Errorf("%w: start it with `featheragent gateway start`", ErrGatewayNotRunning)
		}
		p, _, _ := m.paths()
		return Info{}, fmt.Errorf("%w: connection metadata at %s is invalid; remove it only when no gateway is running: %v", ErrGatewayUnavailable, p, e)
	}
	state, matchErr := processMatches(i)
	switch state {
	case processMatchUnverified:
		return Info{}, fmt.Errorf("%w; it was left running because it may still have active work: %v", ErrGatewayUnavailable, matchErr)
	case processMatchAbsent:
		p, _, _ := m.paths()
		_ = os.Remove(identityPath(i.PID))
		_ = os.Remove(p)
		return Info{}, fmt.Errorf("%w: start it with `featheragent gateway start`", ErrGatewayNotRunning)
	}
	if e = m.probe(i); e != nil {
		if errors.Is(e, ErrGatewayIncompatible) {
			return Info{}, fmt.Errorf("%w; it was left running. When it has no active work, run `featheragent gateway stop` and start this build again", e)
		}
		return Info{}, fmt.Errorf("%w; it was left running because it may still have active work", e)
	}
	return i, nil
}
func GenerateInternalToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
func ServeInternal(args []string) error {
	fs := flag.NewFlagSet("gateway-internal", flag.ContinueOnError)
	addr := fs.String("listen", "127.0.0.1:8765", "")
	token := fs.String("token", "", "")
	if e := fs.Parse(args); e != nil {
		return e
	}
	return runInternal(*addr, *token)
}
func runInternal(addr, token string) error { return serveRuntime(addr, token) }

func urlParse(v string) (*url.URL, error) { return url.Parse(v) }

func processMatches(i Info) (processMatchState, error) {
	switch inspectProcess(i.PID) {
	case processDead:
		return processMatchAbsent, nil
	case processUnverifiable:
		return processMatchUnverified, fmt.Errorf("%w: gateway process %d could not be verified", ErrGatewayUnavailable, i.PID)
	case processAlive:
	default:
		return processMatchUnverified, fmt.Errorf("%w: gateway process %d liveness could not be determined", ErrGatewayUnavailable, i.PID)
	}
	path := identityPath(i.PID)
	st, e := os.Stat(path)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return processMatchUnverified, fmt.Errorf("%w: gateway process %d has no identity file", ErrGatewayUnavailable, i.PID)
		}
		return processMatchUnverified, fmt.Errorf("%w: inspect gateway identity: %v", ErrGatewayUnavailable, e)
	}
	if e = validateIdentityFile(path, st); e != nil {
		return processMatchUnverified, fmt.Errorf("%w: %v", ErrGatewayUnavailable, e)
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return processMatchUnverified, fmt.Errorf("%w: read gateway identity: %v", ErrGatewayUnavailable, e)
	}
	if strings.TrimSpace(string(b)) != i.Token {
		return processMatchUnverified, fmt.Errorf("%w: gateway process %d identity does not match connection credentials", ErrGatewayUnavailable, i.PID)
	}
	return processMatchConfirmed, nil
}

func (m *Manager) acquireLock(ctx context.Context) (func(), error) {
	_, path, _ := m.paths()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e == nil {
			_, _ = fmt.Fprintf(f, "%d", os.Getpid())
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(e, os.ErrExist) {
			return nil, e
		}
		b, _ := os.ReadFile(path)
		pid, _ := strconv.Atoi(string(b))
		if pid > 0 && inspectProcess(pid) == processDead {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("gateway lifecycle operation is already in progress")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
}
