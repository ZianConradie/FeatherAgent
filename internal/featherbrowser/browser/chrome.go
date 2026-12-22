package browser

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	shared "github.com/featheragent/featheragent/internal/featherbrowser/network"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

type paused struct {
	ctx    context.Context
	target *chromedp.Target
	event  *fetch.EventRequestPaused
}
type chromeSession struct {
	ctx         context.Context
	cancel      context.CancelFunc
	allocCancel context.CancelFunc
	stop        func() bool
	closeOnce   sync.Once
	closeErr    error
	server      *http.Server
	queue       chan paused
	workers     sync.WaitGroup
	count       atomic.Int64
	sensitive   atomic.Bool
	session     *Session
	grantMu     sync.Mutex
	grantTarget *chromedp.Target
	grantURL    string
	grantUntil  time.Time
	redirectMu  sync.Mutex
	redirects   map[fetch.RequestID]int
	popups      chan target.ID
}

func openChrome(ctx context.Context, s *Session) (*chromeSession, error) {
	// An unconditionally rejecting proxy prevents ordinary browser network
	// traffic from escaping when a target is not attached to the broker.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "blocked", http.StatusForbidden) }), ReadHeaderTimeout: 3 * time.Second, MaxHeaderBytes: 8192}
	go func() { _ = server.Serve(ln) }()
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts, chromedp.Flag("no-sandbox", false), chromedp.Flag("disable-quic", true),
		// chromedp's automation defaults otherwise disable browser safeguards
		// and OS credential storage. Keep the platform defaults for profiles.
		chromedp.Flag("disable-ipc-flooding-protection", false),
		chromedp.Flag("disable-hang-monitor", false),
		chromedp.Flag("password-store", false), chromedp.Flag("use-mock-keychain", false),
		chromedp.Flag("disable-component-update", true), chromedp.Flag("disable-domain-reliability", true),
		chromedp.Flag("no-pings", true), chromedp.Flag("disable-crash-reporter", true),
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-popup-blocking", false),
		chromedp.Flag("disable-features", "Translate,ServiceWorker,WebRtcHideLocalIpsWithMdns,MediaRouter,BackForwardCache"),
		chromedp.Flag("proxy-server", "http://"+ln.Addr().String()),
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"))
	if !s.opts.Headless {
		opts = append(opts, chromedp.Flag("headless", false))
	}
	if s.opts.Executable != "" {
		opts = append(opts, chromedp.ExecPath(s.opts.Executable))
	}
	if s.opts.ProfileDir != "" {
		opts = append(opts, chromedp.UserDataDir(s.opts.ProfileDir))
	}
	life, cancelLife := context.WithCancel(context.Background())
	alloc, ac := chromedp.NewExecAllocator(life, opts...)
	root, cancelRoot := chromedp.NewContext(alloc, chromedp.WithErrorf(func(string, ...any) {}))
	c := &chromeSession{ctx: root, cancel: func() { cancelLife(); cancelRoot() }, allocCancel: ac, server: server, queue: make(chan paused, 64), session: s, redirects: make(map[fetch.RequestID]int), popups: make(chan target.ID, 32)}
	start, stop := context.WithTimeout(ctx, s.timeout)
	defer stop()
	interrupt := context.AfterFunc(start, cancelLife)
	err = chromedp.Do(root)
	interrupt()
	if err != nil || start.Err() != nil {
		c.close()
		if start.Err() != nil {
			return nil, start.Err()
		}
		return nil, fmt.Errorf("%w: Chromium could not start (check executable and sandbox)", ErrEngine)
	}
	b := chromedp.FromContext(root).Browser
	if _, err = cdp.Call(root, b, cdpbrowser.SetDownloadBehavior, cdpbrowser.SetDownloadBehaviorParams{Behavior: cdpbrowser.SetDownloadBehaviorBehaviorDeny}); err != nil {
		c.close()
		return nil, ErrEngine
	}
	if err = chromedp.ListenBrowser(root, func(ev any) {
		e, ok := ev.(*target.EventTargetCreated)
		if !ok || e.TargetInfo == nil || e.TargetInfo.OpenerID == "" {
			return
		}
		select {
		case c.popups <- e.TargetInfo.TargetID:
		default:
			cancelLife()
		}
	}); err != nil {
		c.close()
		return nil, ErrEngine
	}
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		for {
			select {
			case <-root.Done():
				return
			case id := <-c.popups:
				op, stop := context.WithTimeout(root, 3*time.Second)
				_, _ = cdp.Call(op, b, target.CloseTarget, target.CloseTargetParams{TargetID: id})
				stop()
			}
		}
	}()
	for i := 0; i < 8; i++ {
		c.workers.Add(1)
		go c.worker()
	}
	// Close gracefully on cancellation so persistent cookies can be flushed.
	c.stop = context.AfterFunc(ctx, c.shutdown)
	return c, nil
}
func (c *chromeSession) close() error {
	if c.stop != nil {
		c.stop()
	}
	c.shutdown()
	return c.closeErr
}

func (c *chromeSession) shutdown() {
	c.closeOnce.Do(func() {
		// The browser context may be canceled as Chrome exits normally. Keep
		// the close deadline independent while retaining chromedp's values.
		stop, done := context.WithTimeout(context.WithoutCancel(c.ctx), 8*time.Second)
		c.closeErr = chromedp.Cancel(stop)
		if c.closeErr == nil && stop.Err() != nil {
			c.closeErr = stop.Err()
		}
		done()
		c.cancel()
		c.allocCancel()
		_ = c.server.Close()
		c.workers.Wait()
	})
}
func (c *chromeSession) newTab(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var tabctx context.Context
	listener := func(ev any) {
		e, ok := ev.(*fetch.EventRequestPaused)
		if !ok {
			return
		}
		target := chromedp.FromContext(tabctx).Target
		select {
		case c.queue <- paused{tabctx, target, e}:
		case <-c.ctx.Done():
		default:
			c.cancel()
		}
	}
	var cancel context.CancelFunc
	tabctx, cancel = chromedp.NewContext(c.ctx, chromedp.WithListener(listener))
	start, stop := context.WithTimeout(ctx, c.session.timeout)
	defer stop()
	interrupt := context.AfterFunc(start, cancel)
	err := chromedp.Do(tabctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		if _, err := cdp.Call(ctx, t, network.SetCacheDisabled, network.SetCacheDisabledParams{CacheDisabled: true}); err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, t, network.SetBypassServiceWorker, network.SetBypassServiceWorkerParams{Bypass: true}); err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, t, network.SetBlockedURLs, network.SetBlockedURLsParams{URLPatterns: []*network.BlockPattern{{URLPattern: "file:///*", Block: true}, {URLPattern: "ftp://*/*", Block: true}}}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, t, fetch.Enable, fetch.EnableParams{})
		return err
	}))
	interrupt()
	if err != nil || start.Err() != nil {
		cancel()
		if start.Err() != nil {
			return nil, nil, start.Err()
		}
		return nil, nil, err
	}
	return tabctx, cancel, nil
}
func operation(parent, caller context.Context, timeout time.Duration) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	stop := context.AfterFunc(caller, cancel)
	if caller.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}
func (c *chromeSession) worker() {
	defer c.workers.Done()
	for {
		select {
		case <-c.ctx.Done():
			return
		case p := <-c.queue:
			c.serve(p)
		}
	}
}
func (c *chromeSession) serve(p paused) {
	if p.target == nil {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, c.session.timeout)
	defer cancel()
	fail := func() {
		_, _ = cdp.Call(ctx, p.target, fetch.FailRequest, fetch.FailRequestParams{RequestID: p.event.RequestID, ErrorReason: network.ErrorReasonBlockedByClient})
	}
	e := p.event
	if e.Request == nil || c.count.Add(1) > 1000 {
		fail()
		return
	}
	req := e.Request
	c.redirectMu.Lock()
	depth := 0
	if e.RedirectedRequestID != "" {
		depth = c.redirects[e.RedirectedRequestID] + 1
		delete(c.redirects, e.RedirectedRequestID)
	}
	c.redirects[e.RequestID] = depth
	c.redirectMu.Unlock()
	if depth > c.session.opts.MaxRedirects {
		fail()
		return
	}
	if _, err := security.ValidateURL(req.URL); err != nil {
		fail()
		return
	}
	var body []byte
	if req.Method != "GET" && req.Method != "HEAD" || req.HasPostData {
		c.sensitive.Store(true)
		c.grantMu.Lock()
		u, err := submitDestination(req.URL)
		allowed := err == nil && req.Method == "POST" && p.target == c.grantTarget && u == c.grantURL && time.Now().Before(c.grantUntil)
		if allowed {
			c.grantTarget = nil
		}
		c.grantMu.Unlock()
		if !allowed || req.HasPostData && e.NetworkID == "" {
			fail()
			return
		}
		if !req.HasPostData {
			body = []byte{}
		} else {
			post, err := cdp.Call(ctx, p.target, network.GetRequestPostData, network.GetRequestPostDataParams{RequestID: e.NetworkID})
			if err != nil || len(post.PostData) > 65536 {
				fail()
				return
			}
			body = post.PostData
		}
	}
	switch string(e.ResourceType) {
	case "Image", "Media", "Font":
		if !c.session.resourceAllowed(strings.ToLower(string(e.ResourceType))) {
			fail()
			return
		}
	case "WebSocket", "EventSource", "Ping", "Other":
		fail()
		return
	}
	headers := http.Header{}
	for k, v := range req.Headers {
		if strings.EqualFold(k, "cookie") || strings.EqualFold(k, "authorization") {
			c.sensitive.Store(true)
		}
		switch strings.ToLower(k) {
		case "accept", "accept-language", "user-agent", "cookie", "referer", "origin", "content-type", "sec-fetch-dest", "sec-fetch-mode", "sec-fetch-site":
			if value, ok := v.(string); ok {
				headers.Set(k, value)
			}
		}
	}
	r, err := c.session.net.Do(ctx, shared.Request{Method: req.Method, URL: req.URL, Headers: headers, Body: body, NoRedirect: true, NoRetry: true})
	if err != nil {
		fail()
		return
	}
	cc := strings.ToLower(strings.Join(r.Headers.Values("Cache-Control"), ","))
	if len(r.Headers.Values("Set-Cookie")) > 0 || strings.Contains(cc, "no-store") || strings.Contains(cc, "private") || strings.Join(r.Headers.Values("Vary"), "") != "" {
		c.sensitive.Store(true)
	}
	if strings.Contains(strings.ToLower(r.Headers.Get("Content-Disposition")), "attachment") {
		fail()
		return
	}
	if r.StatusCode >= 300 && r.StatusCode < 400 {
		base, _ := url.Parse(req.URL)
		loc, err := base.Parse(r.Headers.Get("Location"))
		if err != nil || r.Headers.Get("Location") == "" {
			fail()
			return
		}
		if _, err = security.ValidateURL(loc.String()); err != nil {
			fail()
			return
		}
	}
	h := make([]*fetch.HeaderEntry, 0)
	for k, values := range r.Headers {
		switch strings.ToLower(k) {
		case "content-encoding", "content-length", "transfer-encoding", "connection", "keep-alive", "upgrade", "proxy-authenticate", "proxy-authorization", "trailer":
			continue
		}
		for _, v := range values {
			h = append(h, &fetch.HeaderEntry{Name: k, Value: v})
		}
	}
	_, err = cdp.Call(ctx, p.target, fetch.FulfillRequest, fetch.FulfillRequestParams{RequestID: e.RequestID, ResponseCode: int64(r.StatusCode), ResponseHeaders: h, Body: r.Body})
	if err != nil {
		fail()
	}
}

// submitDestination compares the complete HTTP request target. Fragments
// never reach the server and an empty path is sent as "/".
func submitDestination(raw string) (string, error) {
	u, err := security.ValidateURL(raw)
	if err != nil {
		return "", err
	}
	u.Fragment, u.RawFragment = "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}
func (s *Session) resourceAllowed(name string) bool {
	for _, r := range s.opts.Resources {
		if r == name {
			return true
		}
	}
	return false
}
func (c *chromeSession) navigate(ctx context.Context, t *tab, raw string) error {
	op, done := operation(t.ctx, ctx, c.session.timeout)
	defer done()
	r, err := chromedp.Run(op, chromedp.NavigateResponse(raw))
	if err != nil {
		if op.Err() != nil && t.cancel != nil {
			t.cancel()
		}
		if op.Err() != nil {
			return op.Err()
		}
		return ErrNavigation
	}
	if r != nil && r.Status >= 400 {
		return fmt.Errorf("%w: HTTP status %d", ErrNavigation, r.Status)
	}
	return nil
}

func (c *chromeSession) history(ctx context.Context, t *tab, direction string) error {
	op, done := operation(t.ctx, ctx, c.session.timeout)
	defer done()
	action := chromedp.NavigateBack()
	if direction == "forward" {
		action = chromedp.NavigateForward()
	}
	return chromedp.Do(op, action)
}
