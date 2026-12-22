// Package browser provides bounded HTTP and Chromium browsing sessions.
package browser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/featherbrowser/network"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
	"golang.org/x/net/html"
)

var (
	ErrEngine     = errors.New("browser engine unavailable or unsupported")
	ErrAction     = errors.New("browser action requires authorization or is unsupported")
	ErrReference  = errors.New("stale or unknown browser element reference")
	ErrClosed     = errors.New("browser session closed")
	ErrLimit      = errors.New("browser resource limit exceeded")
	ErrNavigation = errors.New("browser navigation failed")
)

type Options struct {
	Engine       string
	Headless     bool
	Executable   string
	ProfileDir   string
	Resources    []string
	Fetch        func(context.Context, string) (string, []byte, bool, error)
	MaxRedirects int
}
type Element struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	Name string `json:"name"`
}
type Snapshot struct {
	URL      string    `json:"url"`
	Title    string    `json:"title"`
	Text     string    `json:"text"`
	Elements []Element `json:"elements,omitempty"`
	Revision string    `json:"revision"`
	Stale    bool      `json:"stale,omitempty"`
	Removed  []string  `json:"removed,omitempty"`
	Changed  []Element `json:"changed,omitempty"`
}
type Action struct {
	Type        string `json:"type"`
	Ref         string `json:"ref,omitempty"`
	Value       string `json:"value,omitempty"`
	Authorized  bool   `json:"authorized,omitempty"`
	AllowSubmit bool   `json:"allow_submit,omitempty"`
	// SubmitURL identifies the exact same-origin POST destination authorized
	// for an AllowSubmit click. It is required when AllowSubmit is true.
	SubmitURL string `json:"submit_url,omitempty"`
}
type Session struct {
	mu      sync.Mutex
	net     Network
	opts    Options
	offline bool
	closed  bool
	chrome  *chromeSession
	tabs    map[string]*tab
	next    int
	timeout time.Duration
}

// Network is the shared bounded HTTP transport used by both browser tiers.
type Network interface {
	Get(context.Context, string) (*network.Response, error)
	Do(context.Context, network.Request) (*network.Response, error)
}
type tab struct {
	ctx        context.Context
	cancel     context.CancelFunc
	snap       Snapshot
	history    []string
	index      int
	refs       map[string]string
	generation int
	body       []byte
	token      string
	previous   Snapshot
}

func Open(ctx context.Context, n Network, opts Options, offline bool, timeout time.Duration) (*Session, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Engine == "" || opts.Engine == "auto" {
		opts.Engine = "http"
	}
	if opts.Engine != "http" && opts.Engine != "chromium" {
		return nil, ErrEngine
	}
	if timeout <= 0 {
		return nil, ErrLimit
	}
	s := &Session{net: n, opts: opts, offline: offline, tabs: map[string]*tab{}, timeout: timeout}
	if opts.Engine == "chromium" {
		if offline {
			return nil, security.ErrOffline
		}
		c, err := openChrome(ctx, s)
		if err != nil {
			return nil, err
		}
		s.chrome = c
	}
	if err := s.newTab(ctx, "1"); err != nil {
		s.Close()
		return nil, err
	}
	s.next = 1
	return s, nil
}
func (s *Session) newTab(ctx context.Context, id string) error {
	t := &tab{refs: map[string]string{}, index: -1}
	var token [12]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	t.token = hex.EncodeToString(token[:])
	if s.chrome != nil {
		c, cancel, err := s.chrome.newTab(ctx)
		if err != nil {
			return err
		}
		t.ctx, t.cancel = c, cancel
	}
	s.tabs[id] = t
	return nil
}
func (s *Session) NewTab(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrClosed
	}
	if len(s.tabs) >= 8 {
		return "", ErrLimit
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.next++
	id := fmt.Sprint(s.next)
	return id, s.newTab(ctx, id)
}
func (s *Session) CloseTab(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tabs[id]
	if !ok {
		return ErrReference
	}
	if t.cancel != nil {
		t.cancel()
	}
	delete(s.tabs, id)
	return nil
}
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	for _, t := range s.tabs {
		if t.cancel != nil {
			t.cancel()
		}
	}
	if s.chrome != nil {
		return s.chrome.close()
	}
	return nil
}
func (s *Session) get(id string) (*tab, error) {
	if s.closed {
		return nil, ErrClosed
	}
	if id == "" {
		id = "1"
	}
	t, ok := s.tabs[id]
	if !ok {
		return nil, ErrReference
	}
	return t, nil
}
func (s *Session) Navigate(ctx context.Context, id, raw string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.get(id)
	if err != nil {
		return Snapshot{}, err
	}
	snap, err := s.navigate(ctx, t, raw)
	if err == nil {
		t.remember(snap.URL)
	}
	return snap, err
}

func (t *tab) remember(raw string) {
	t.history = append(t.history[:t.index+1], raw)
	if len(t.history) > 100 {
		t.history = t.history[1:]
	}
	t.index = len(t.history) - 1
}
func (s *Session) navigate(ctx context.Context, t *tab, raw string) (Snapshot, error) {
	if ctx == nil {
		return Snapshot{}, errors.New("nil context")
	}
	if _, err := security.ValidateURL(raw); err != nil {
		return Snapshot{}, err
	}
	if s.offline && (s.chrome != nil || s.opts.Fetch == nil) {
		return Snapshot{}, security.ErrOffline
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if s.chrome != nil {
		// A canceled navigation closes its target. Create a fresh target on
		// the next navigation rather than leaving the tab permanently broken.
		if t.ctx.Err() != nil {
			next, stop, err := s.chrome.newTab(ctx)
			if err != nil {
				return Snapshot{}, err
			}
			t.ctx, t.cancel = next, stop
			t.snap, t.refs = Snapshot{}, map[string]string{}
		}
		if err := s.chrome.navigate(ctx, t, raw); err != nil {
			return Snapshot{}, err
		}
		return s.snapshotChrome(ctx, t, "")
	}
	var final string
	var body []byte
	var stale bool
	if s.opts.Fetch != nil {
		var err error
		final, body, stale, err = s.opts.Fetch(ctx, raw)
		if err != nil {
			return Snapshot{}, err
		}
	} else {
		r, err := s.net.Get(ctx, raw)
		if err != nil {
			return Snapshot{}, err
		}
		if r.StatusCode < 200 || r.StatusCode >= 300 {
			return Snapshot{}, fmt.Errorf("%w: HTTP status %d", ErrNavigation, r.StatusCode)
		}
		final, body = r.URL, r.Body
	}
	snap, refs := staticSnapshot(final, body)
	t.body = body
	snap.Stale = stale
	t.generation++
	scoped := map[string]string{}
	for i := range snap.Elements {
		old := snap.Elements[i].ID
		id := fmt.Sprintf("%s:r%d:%s", t.token, t.generation, old)
		snap.Elements[i].ID = id
		scoped[id] = refs[old]
	}
	snap.Revision = revision(snap)
	t.previous = t.snap
	t.snap, t.refs = snap, scoped
	return snap, nil
}

// HTML returns the current document for the shared extraction pipeline.
func (s *Session) HTML(ctx context.Context, id string) (string, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.get(id)
	if err != nil {
		return "", nil, err
	}
	if ctx == nil {
		return "", nil, errors.New("nil context")
	}
	if err = ctx.Err(); err != nil {
		return "", nil, err
	}
	if s.chrome == nil {
		return t.snap.URL, append([]byte(nil), t.body...), nil
	}
	return s.chrome.html(ctx, t)
}

// Cacheable reports whether the browser observed any private response,
// cookies or state-changing request during this session.
func (s *Session) Cacheable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && (s.chrome == nil || !s.chrome.sensitive.Load())
}
func (s *Session) Read(ctx context.Context, id, previous string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.get(id)
	if err != nil {
		return Snapshot{}, err
	}
	if err = ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if s.chrome != nil {
		return s.snapshotChrome(ctx, t, previous)
	}
	return delta(t.snap, t.previous, previous), nil
}
func (s *Session) Act(ctx context.Context, id string, a Action) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.get(id)
	if err != nil {
		return Snapshot{}, err
	}
	if ctx == nil {
		return Snapshot{}, errors.New("nil context")
	}
	if err = ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	switch a.Type {
	case "back", "forward":
		if s.chrome != nil {
			if err := s.chrome.history(ctx, t, a.Type); err != nil {
				return Snapshot{}, err
			}
			return s.snapshotChrome(ctx, t, "")
		}
		i := t.index - 1
		if a.Type == "forward" {
			i = t.index + 1
		}
		if i < 0 || i >= len(t.history) {
			return Snapshot{}, ErrReference
		}
		snap, e := s.navigate(ctx, t, t.history[i])
		if e == nil {
			t.index = i
		}
		return snap, e
	case "wait":
		d, e := time.ParseDuration(a.Value)
		if e != nil || d < 0 || d > s.timeout {
			return Snapshot{}, ErrLimit
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		case <-timer.C:
		}
		if s.chrome != nil {
			return s.snapshotChrome(ctx, t, "")
		}
		return t.snap, nil
	case "scroll":
		if s.chrome == nil {
			return t.snap, nil
		}
	case "click", "type", "select":
		if !a.Authorized {
			return Snapshot{}, ErrAction
		}
		if s.chrome == nil && (a.AllowSubmit || a.SubmitURL != "") {
			return Snapshot{}, ErrAction
		}
		if _, ok := t.refs[a.Ref]; !ok {
			return Snapshot{}, ErrReference
		}
		if s.chrome == nil {
			target := t.refs[a.Ref]
			if a.Type != "click" || target == "" {
				return Snapshot{}, ErrAction
			}
			snap, e := s.navigate(ctx, t, target)
			if e == nil {
				t.remember(snap.URL)
			}
			return snap, e
		}
	default:
		return Snapshot{}, ErrAction
	}
	if len(a.Value) > 8192 {
		return Snapshot{}, ErrLimit
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if err = s.chrome.act(ctx, t, a); err != nil {
		return Snapshot{}, err
	}
	return s.snapshotChrome(ctx, t, "")
}
func (s *Session) Screenshot(ctx context.Context, id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.get(id)
	if err != nil {
		return nil, err
	}
	if s.chrome == nil {
		return nil, ErrEngine
	}
	return s.chrome.screenshot(ctx, t, s.timeout)
}
func (s *Session) Download(ctx context.Context, raw, dir, name string, authorized bool) error {
	if !authorized {
		return ErrAction
	}
	if s.offline {
		return security.ErrOffline
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:\x00") || len(name) > 128 {
		return ErrAction
	}
	data, err := s.DownloadBytes(ctx, raw, authorized)
	if err != nil {
		return err
	}
	return writeDownload(ctx, dir, name, data)
}

// DownloadBytes retrieves an explicitly authorized download through the
// shared bounded network client without writing it to disk.
func (s *Session) DownloadBytes(ctx context.Context, raw string, authorized bool) ([]byte, error) {
	if !authorized {
		return nil, ErrAction
	}
	if s.offline {
		return nil, security.ErrOffline
	}
	r, err := s.net.Get(ctx, raw)
	if err != nil {
		return nil, err
	}
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		return nil, fmt.Errorf("download HTTP status %d", r.StatusCode)
	}
	return r.Body, nil
}

func staticSnapshot(raw string, body []byte) (Snapshot, map[string]string) {
	u, _ := url.Parse(raw)
	root, _ := html.Parse(strings.NewReader(string(body)))
	snap := Snapshot{URL: raw}
	refs := map[string]string{}
	var text strings.Builder
	textRunes := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil || textRunes >= 50000 {
			return
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "template", "nav", "footer":
				return
			}
			if n.Data == "title" {
				if n.FirstChild != nil {
					snap.Title = limitRunes(n.FirstChild.Data, 512)
				}
				return
			}
			if n.Data == "a" && len(snap.Elements) < 200 {
				for _, a := range n.Attr {
					if a.Key == "href" {
						v, e := url.Parse(a.Val)
						if e == nil && u != nil {
							v = u.ResolveReference(v)
							if _, e = security.ValidateURL(v.String()); e == nil {
								id := fmt.Sprintf("e%d", len(snap.Elements)+1)
								name := nodeText(n)
								snap.Elements = append(snap.Elements, Element{id, "link", name})
								refs[id] = v.String()
							}
						}
					}
				}
			}
		}
		if n.Type == html.TextNode {
			v := strings.TrimSpace(n.Data)
			if v != "" {
				v = limitRunes(v, 50000-textRunes)
				text.WriteString(v)
				textRunes += utf8.RuneCountInString(v)
				if textRunes < 50000 {
					text.WriteByte('\n')
					textRunes++
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	snap.Text = limitRunes(text.String(), 50000)
	return snap, refs
}
func nodeText(n *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if b.Len() > 512 {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(limitRunes(n.Data, 128))
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(n)
	return limitRunes(strings.TrimSpace(b.String()), 128)
}
func limitRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
