package browser

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"strings"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

func revision(s Snapshot) string {
	s.Revision = ""
	s.Removed = nil
	s.Changed = nil
	b, _ := json.Marshal(s)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}
func difference(s Snapshot, previous string) Snapshot {
	if previous != "" && previous == s.Revision {
		s.Text = ""
		s.Elements = nil
	}
	return s
}

const snapshotJS = `((token) => {
 let state=window.__featherState;
 if(!state || state.doc!==document) {
  state={doc:document,token,ids:new WeakMap(),nodes:new Map(),next:0};
  window.__featherState=state;
 }
 const nodes=Array.from(document.querySelectorAll('a[href],button,input:not([type=hidden]),textarea,select,[role=button],[role=link],[role=checkbox],[role=combobox]')).slice(0,200).filter(e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length));
 state.nodes.clear();
 const elements=nodes.map(e=>{
  let id=state.ids.get(e);
  if(!id){id=state.token+':'+(++state.next);state.ids.set(e,id)}
  state.nodes.set(id,e);
  return {id,role:e.getAttribute('role')||({A:'link',BUTTON:'button',INPUT:'textbox',TEXTAREA:'textbox',SELECT:'combobox'}[e.tagName]||'control'),name:(e.getAttribute('aria-label')||e.getAttribute('alt')||e.innerText||e.getAttribute('placeholder')||e.getAttribute('name')||'').slice(0,128)};
 });
 for(const [id,e] of state.nodes)if(!e.isConnected)state.nodes.delete(id);
 return {url:location.href,title:document.title.slice(0,512),text:(document.body?.innerText||'').slice(0,100000),elements};
})(%s)`

func (s *Session) snapshotChrome(ctx context.Context, t *tab, previous string) (Snapshot, error) {
	op, done := operation(t.ctx, ctx, s.timeout)
	defer done()
	var token [12]byte
	if _, err := rand.Read(token[:]); err != nil {
		return Snapshot{}, err
	}
	js := fmt.Sprintf(snapshotJS, "\""+hex.EncodeToString(token[:])+"\"")
	snap, err := chromedp.Run(op, chromedp.Evaluate[Snapshot](js))
	if err != nil {
		if op.Err() != nil {
			return Snapshot{}, op.Err()
		}
		return Snapshot{}, ErrNavigation
	}
	if _, err = security.ValidateURL(snap.URL); err != nil {
		if t.cancel != nil {
			t.cancel()
		}
		t.snap, t.refs = Snapshot{}, map[string]string{}
		return Snapshot{}, ErrNavigation
	}
	snap.Text = limitRunes(snap.Text, 50000)
	old := t.snap
	refs := map[string]string{}
	for _, e := range snap.Elements {
		refs[e.ID] = e.ID
	}
	snap.Revision = revision(snap)
	t.snap, t.refs = snap, refs
	return delta(snap, old, previous), nil
}
func delta(s, old Snapshot, previous string) Snapshot {
	if previous == "" || previous != old.Revision {
		return s
	}
	if s.Revision == previous {
		s.Text = ""
		s.Elements = nil
		return s
	}
	before := map[string]Element{}
	for _, e := range old.Elements {
		before[e.ID] = e
	}
	for _, e := range s.Elements {
		if b, ok := before[e.ID]; !ok || b != e {
			s.Changed = append(s.Changed, e)
		}
		delete(before, e.ID)
	}
	for _, e := range old.Elements {
		if _, ok := before[e.ID]; ok {
			s.Removed = append(s.Removed, e.ID)
		}
	}
	return s
}
func (c *chromeSession) act(ctx context.Context, t *tab, a Action) error {
	if a.AllowSubmit {
		if a.Type != "click" || !a.Authorized || a.SubmitURL == "" {
			return ErrAction
		}
		current, err := security.ValidateURL(t.snap.URL)
		if err != nil {
			return ErrReference
		}
		destination, err := security.ValidateURL(a.SubmitURL)
		if err != nil || current.Scheme != destination.Scheme || current.Host != destination.Host {
			return ErrAction
		}
		grant, err := submitDestination(a.SubmitURL)
		if err != nil {
			return ErrAction
		}
		c.grantMu.Lock()
		c.grantTarget = chromedp.FromContext(t.ctx).Target
		c.grantURL = grant
		c.grantUntil = time.Now().Add(2 * time.Second)
		c.grantMu.Unlock()
	} else if a.SubmitURL != "" {
		return ErrAction
	}
	// Interactions may introduce user-entered or authenticated content into
	// the rendered document even when no cookie or POST was observed.
	if a.Type == "click" || a.Type == "type" || a.Type == "select" {
		c.sensitive.Store(true)
	}
	op, done := operation(t.ctx, ctx, c.session.timeout)
	defer done()
	index := ""
	if a.Type != "scroll" {
		id, ok := t.refs[a.Ref]
		if !ok {
			return ErrReference
		}
		encoded, _ := json.Marshal(id)
		index = string(encoded)
	}
	value, _ := json.Marshal(a.Value)
	var js string
	switch a.Type {
	case "click":
		js = fmt.Sprintf(`(()=>{let e=window.__featherState?.nodes.get(%s);if(!e||!e.isConnected)throw Error('stale reference');e.click()})()`, index)
	case "type":
		js = fmt.Sprintf(`(()=>{let e=window.__featherState?.nodes.get(%s);if(!e||!e.isConnected||!['INPUT','TEXTAREA'].includes(e.tagName))throw Error('stale reference');e.focus();e.value=%s;e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}))})()`, index, value)
	case "select":
		js = fmt.Sprintf(`(()=>{let e=window.__featherState?.nodes.get(%s);if(!e||!e.isConnected||e.tagName!=='SELECT')throw Error('stale reference');e.value=%s;e.dispatchEvent(new Event('change',{bubbles:true}))})()`, index, value)
	case "scroll":
		js = `window.scrollBy(0,Math.min(2000,window.innerHeight))`
	default:
		return ErrAction
	}
	var err error
	if a.Type == "click" {
		err = clickAndWait(op, t, js+";true")
	} else {
		_, err = chromedp.Run(op, chromedp.Evaluate[bool](js+";true"))
	}
	if err != nil {
		if strings.Contains(err.Error(), "stale reference") {
			return ErrReference
		}
		if op.Err() != nil {
			return op.Err()
		}
		return ErrNavigation
	}
	return nil
}

// Wait for a navigation initiated by a click without blocking on buttons or
// SPA handlers that do not navigate. RunResponse handles load and redirect
// events, while the short grace period allows a non-navigation click to return.
func clickAndWait(ctx context.Context, t *tab, js string) error {
	target := chromedp.FromContext(t.ctx).Target
	tree, err := cdp.Call(ctx, target, page.GetFrameTree, cdp.Empty{})
	if err != nil || tree.FrameTree == nil || tree.FrameTree.Frame == nil {
		return ErrNavigation
	}
	frame := tree.FrameTree.Frame.ID
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	started := make(chan struct{}, 1)
	if err := chromedp.Listen(run, func(ev any) {
		var main bool
		switch e := ev.(type) {
		case *page.EventFrameRequestedNavigation:
			main = e.FrameID == frame && e.Disposition == page.ClientNavigationDispositionCurrentTab
		case *page.EventFrameStartedNavigating:
			main = e.FrameID == frame
		}
		if main {
			select {
			case started <- struct{}{}:
			default:
			}
		}
	}); err != nil {
		return err
	}
	evaluated := make(chan error, 1)
	result := make(chan error, 1)
	go func() {
		_, err := chromedp.RunResponse(run, func(ctx context.Context, target *chromedp.Target) (chromedp.Void, error) {
			_, err := chromedp.Evaluate[bool](js)(ctx, target)
			evaluated <- err
			return chromedp.Void{}, err
		})
		result <- err
	}()
	select {
	case err := <-evaluated:
		if err != nil {
			return err
		}
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
	timer := time.NewTimer(150 * time.Millisecond)
	defer timer.Stop()
	select {
	case err := <-result:
		return err
	case <-started:
		select {
		case err := <-result:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	case <-timer.C:
		cancel()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *chromeSession) screenshot(ctx context.Context, t *tab, timeout time.Duration) ([]byte, error) {
	op, done := operation(t.ctx, ctx, timeout)
	defer done()
	return chromedp.Run(op, chromedp.CaptureScreenshot())
}

func (c *chromeSession) html(ctx context.Context, t *tab) (string, []byte, error) {
	op, done := operation(t.ctx, ctx, c.session.timeout)
	defer done()
	type result struct {
		URL  string `json:"url"`
		HTML string `json:"html"`
	}
	r, err := chromedp.Run(op, chromedp.Evaluate[result](`({url:location.href,html:(document.documentElement?.outerHTML||'').slice(0,2097153)})`))
	if err != nil {
		return "", nil, err
	}
	if _, err = security.ValidateURL(r.URL); err != nil {
		return "", nil, err
	}
	if len(r.HTML) > 2<<20 {
		return "", nil, ErrLimit
	}
	return r.URL, []byte(r.HTML), nil
}
