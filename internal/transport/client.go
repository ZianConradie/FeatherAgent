package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/gorilla/websocket"
)

var ErrProtocolVersion = errors.New("unsupported FeatherAgent protocol version")

type NetworkClient struct {
	BaseURL, Token string
	HTTP           *http.Client
	seq            atomic.Uint64
	mu             sync.Mutex
	ops            map[string]*remoteOp
}
type remoteOp struct {
	events chan agent.Event
	result chan agent.Result
	once   sync.Once
	err    error
}

func NewNetworkClient(base, token string) *NetworkClient {
	return &NetworkClient{BaseURL: strings.TrimRight(base, "/"), Token: token, HTTP: &http.Client{Timeout: 30 * time.Second}, ops: map[string]*remoteOp{}}
}
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return hex.EncodeToString(b), nil
}
func (n *NetworkClient) rpc(ctx context.Context, op string, a any, out any) error {
	id := strconv.FormatUint(n.seq.Add(1), 10)
	body, e := json.Marshal(envelope{Version: Version, ID: id, Op: op, Args: mustJSON(a)})
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, n.BaseURL+"/v1/rpc", bytes.NewReader(body))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+n.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := n.HTTP.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	var v response
	if e = json.NewDecoder(resp.Body).Decode(&v); e != nil {
		return e
	}
	if v.Version != Version || resp.StatusCode == http.StatusUpgradeRequired {
		return ErrProtocolVersion
	}
	if v.Error != nil {
		return fmt.Errorf("%s: %s", v.Error.Code, v.Error.Message)
	}
	if out != nil {
		b, _ := json.Marshal(v.Result)
		return json.Unmarshal(b, out)
	}
	return nil
}
func mustJSON(x any) json.RawMessage { b, _ := json.Marshal(x); return b }

type rpcArgs struct {
	Session     string              `json:"session,omitempty"`
	Dir         string              `json:"dir,omitempty"`
	Input       string              `json:"input,omitempty"`
	After       uint64              `json:"after,omitempty"`
	Turn        string              `json:"turn,omitempty"`
	Interaction string              `json:"interaction,omitempty"`
	Answers     []string            `json:"answers,omitempty"`
	Scope       gateway.ConfigScope `json:"scope,omitempty"`
	Update      client.ConfigUpdate `json:"update,omitempty"`
	Name        string              `json:"name,omitempty"`
	File        string              `json:"file,omitempty"`
	Worker      string              `json:"worker,omitempty"`
	Enabled     bool                `json:"enabled,omitempty"`
}

func (n *NetworkClient) call(c context.Context, op string, a rpcArgs, out any) error {
	return n.rpc(c, op, a, out)
}
func (n *NetworkClient) Create(c context.Context, d string) (client.Session, error) {
	var x client.Session
	e := n.call(c, "create", rpcArgs{Dir: d}, &x)
	return x, e
}
func (n *NetworkClient) Resume(c context.Context, id string) (client.Session, error) {
	var x client.Session
	e := n.call(c, "resume", rpcArgs{Session: id}, &x)
	return x, e
}
func (n *NetworkClient) List(c context.Context) ([]client.Session, error) {
	var x []client.Session
	e := n.call(c, "list", rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) Close(c context.Context, id string) error {
	return n.call(c, "close", rpcArgs{Session: id}, nil)
}
func (n *NetworkClient) start(c context.Context, op string, a rpcArgs) (client.Turn, error) {
	id := strconv.FormatUint(n.seq.Add(1), 10)
	var x struct {
		OperationID string `json:"operation_id"`
	}
	if e := n.rpcID(c, op, a, id, &x); e != nil {
		return client.Turn{}, e
	}
	r := n.newOp(id)
	return client.Turn{Events: r.events, Result: r.result}, nil
}
func (n *NetworkClient) Start(c context.Context, id, input string) (client.Turn, error) {
	return n.start(c, "start", rpcArgs{Session: id, Input: input})
}
func (n *NetworkClient) InvokeSkill(c context.Context, id, name, input string) (client.Turn, error) {
	return n.start(c, "invoke_skill", rpcArgs{Session: id, Name: name, Input: input})
}
func (n *NetworkClient) rpcID(c context.Context, op string, a rpcArgs, id string, out any) error {
	b, _ := json.Marshal(envelope{Version: Version, ID: id, Op: op, Args: mustJSON(a)})
	req, e := http.NewRequestWithContext(c, "POST", n.BaseURL+"/v1/rpc", bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+n.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := n.HTTP.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	var v response
	if e = json.NewDecoder(resp.Body).Decode(&v); e != nil {
		return e
	}
	if v.Version != Version || resp.StatusCode == 426 {
		return ErrProtocolVersion
	}
	if v.Error != nil {
		return errors.New(v.Error.Code + ": " + v.Error.Message)
	}
	b, _ = json.Marshal(v.Result)
	return json.Unmarshal(b, out)
}
func (n *NetworkClient) newOp(id string) *remoteOp {
	r := &remoteOp{events: make(chan agent.Event, 32), result: make(chan agent.Result, 1)}
	n.mu.Lock()
	n.ops[id] = r
	n.mu.Unlock()
	go n.watchOperation(id, r)
	return r
}
func (n *NetworkClient) watchOperation(id string, r *remoteOp) {
	cursor := uint64(0)
	defer r.once.Do(func() { close(r.events); close(r.result); n.mu.Lock(); delete(n.ops, id); n.mu.Unlock() })
	for tries := 0; tries < 1000000; tries++ {
		conn, _, e := n.dialOperation(id, cursor)
		if e != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}

		for {
			var v response
			if e = conn.ReadJSON(&v); e != nil {
				break
			}
			if v.ID == "snapshot" {
				continue
			}

			if v.ID == "operation_event" {
				var frame struct {
					Cursor uint64      `json:"cursor"`
					Event  agent.Event `json:"event"`
				}
				b, _ := json.Marshal(v.Result)
				_ = json.Unmarshal(b, &frame)
				if frame.Cursor > cursor {
					r.events <- frame.Event
					cursor = frame.Cursor
				}
			} else if v.ID == "operation_result" {
				b, _ := json.Marshal(v.Result)
				var result agent.Result
				_ = json.Unmarshal(b, &result)
				r.result <- result
				_ = conn.Close()
				return
			}
		}
		_ = conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
}
func (n *NetworkClient) dialOperation(id string, cursor uint64) (*websocket.Conn, *http.Response, error) {
	u, e := url.Parse(n.BaseURL + "/v1/events")
	if e != nil {
		return nil, nil, e
	}
	u.Scheme = map[string]string{"http": "ws", "https": "wss"}[u.Scheme]
	q := u.Query()
	q.Set("version", Version)
	q.Set("watch", id)
	q.Set("cursor", strconv.FormatUint(cursor, 10))
	u.RawQuery = q.Encode()
	return websocket.DefaultDialer.Dial(u.String(), http.Header{"Authorization": []string{"Bearer " + n.Token}})
}
func (n *NetworkClient) dialEvents(id string, after uint64) (*websocket.Conn, *http.Response, error) {
	u, e := url.Parse(n.BaseURL + "/v1/events")
	if e != nil {
		return nil, nil, e
	}
	u.Scheme = map[string]string{"http": "ws", "https": "wss"}[u.Scheme]
	q := u.Query()
	q.Set("version", Version)
	q.Set("session", id)
	q.Set("after", strconv.FormatUint(after, 10))
	u.RawQuery = q.Encode()
	h := http.Header{"Authorization": []string{"Bearer " + n.Token}}
	return websocket.DefaultDialer.Dial(u.String(), h)
}
func (n *NetworkClient) Subscribe(ctx context.Context, id string, after uint64) (*client.Subscription, error) {
	c, _, e := n.dialEvents(id, after)
	if e != nil {
		return nil, e
	}
	var init response
	if e = c.ReadJSON(&init); e != nil {
		c.Close()
		return nil, e
	}
	if init.Version != Version {
		c.Close()
		return nil, ErrProtocolVersion
	}
	var p struct {
		Snapshot client.Snapshot `json:"snapshot"`
		Replay   []client.Event  `json:"replay"`
		Recovery bool            `json:"recovery_required"`
	}
	b, _ := json.Marshal(init.Result)
	if e = json.Unmarshal(b, &p); e != nil {
		c.Close()
		return nil, e
	}
	ch := make(chan client.Event, 64)
	done := make(chan struct{})
	var once sync.Once
	sub := client.NewRemoteSubscription(p.Snapshot, p.Replay, p.Recovery, ch, done, func() { once.Do(func() { _ = c.Close() }) })
	go func() {
		defer close(ch)
		defer close(done)
		cursor := after
		current := c
		for tries := 0; tries < 1000000; tries++ {
			for {
				var v response
				if current.ReadJSON(&v) != nil {
					break
				}
				if v.ID != "event" {
					continue
				}
				var ev client.Event
				raw, _ := json.Marshal(v.Result)
				if json.Unmarshal(raw, &ev) != nil || ev.Sequence <= cursor {
					continue
				}
				cursor = ev.Sequence
				select {
				case ch <- ev:
				case <-ctx.Done():
					_ = current.Close()
					return
				}
			}
			_ = current.Close()
			if ctx.Err() != nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
			next, _, dialErr := n.dialEvents(id, cursor)
			if dialErr != nil || next == nil {
				continue
			}
			current = next
			var recovery response
			if current.ReadJSON(&recovery) != nil {
				_ = current.Close()
				continue
			}
			if recovery.Version != Version {
				_ = current.Close()
				return
			}
			var state struct {
				Snapshot client.Snapshot `json:"snapshot"`
				Replay   []client.Event  `json:"replay"`
				Recovery bool            `json:"recovery_required"`
			}
			raw, _ := json.Marshal(recovery.Result)
			if json.Unmarshal(raw, &state) == nil {
				for _, ev := range state.Replay {
					if ev.Sequence <= cursor {
						continue
					}
					cursor = ev.Sequence
					select {
					case ch <- ev:
					case <-ctx.Done():
						_ = current.Close()
						return
					}
				}
			}
		}
	}()
	go func() {
		select {
		case <-ctx.Done():
			sub.Close()
		case <-done:
		}
	}()
	return sub, nil
}
func (n *NetworkClient) one(c context.Context, op, id string, a rpcArgs, out any) error {
	a.Session = id
	return n.call(c, op, a, out)
}
func (n *NetworkClient) Cancel(c context.Context, id string) error {
	return n.one(c, "cancel", id, rpcArgs{}, nil)
}
func (n *NetworkClient) Queue(c context.Context, id, text string) error {
	return n.one(c, "queue", id, rpcArgs{Input: text}, nil)
}
func (n *NetworkClient) PauseQueue(c context.Context, id string) error {
	return n.one(c, "pause_queue", id, rpcArgs{}, nil)
}
func (n *NetworkClient) ResumeQueue(c context.Context, id string) error {
	return n.one(c, "resume_queue", id, rpcArgs{}, nil)
}
func (n *NetworkClient) ClearQueue(c context.Context, id string) error {
	return n.one(c, "clear_queue", id, rpcArgs{}, nil)
}
func (n *NetworkClient) Steer(c context.Context, id, text string) error {
	return n.one(c, "steer", id, rpcArgs{Input: text}, nil)
}
func (n *NetworkClient) SideQuestion(c context.Context, id, text string) (string, error) {
	var x string
	e := n.one(c, "side_question", id, rpcArgs{Input: text}, &x)
	return x, e
}
func (n *NetworkClient) ProviderHealth(c context.Context, id string) (gateway.ProviderHealthReport, error) {
	var x gateway.ProviderHealthReport
	e := n.one(c, "provider_health", id, rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) PendingInteractions(c context.Context, id string) ([]client.Interaction, error) {
	var x []client.Interaction
	e := n.one(c, "pending_interactions", id, rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) RespondInteraction(c context.Context, id, turn, i string, answers []string) error {
	return n.one(c, "respond_interaction", id, rpcArgs{Turn: turn, Interaction: i, Answers: answers}, nil)
}
func (n *NetworkClient) History(c context.Context, id string) ([]client.HistoryRecord, error) {
	var x []client.HistoryRecord
	e := n.one(c, "history", id, rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) Config(c context.Context, id string, scope gateway.ConfigScope) (client.Config, error) {
	var x client.Config
	e := n.one(c, "config", id, rpcArgs{Scope: scope}, &x)
	return x, e
}
func (n *NetworkClient) UpdateConfig(c context.Context, id string, u client.ConfigUpdate) error {
	return n.one(c, "update_config", id, rpcArgs{Update: u}, nil)
}
func (n *NetworkClient) ListSkills(c context.Context, id string) ([]client.Skill, error) {
	var x []client.Skill
	e := n.one(c, "list_skills", id, rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) ReadSkill(c context.Context, id, name, file string) (client.SkillContent, error) {
	var x client.SkillContent
	e := n.one(c, "read_skill", id, rpcArgs{Name: name, File: file}, &x)
	return x, e
}
func (n *NetworkClient) Compact(c context.Context, id string) (client.Compaction, error) {
	opid := strconv.FormatUint(n.seq.Add(1), 10)
	var v struct {
		OperationID string `json:"operation_id"`
	}
	if e := n.rpcID(c, "compact", rpcArgs{Session: id}, opid, &v); e != nil {
		return client.Compaction{}, e
	}
	r := n.newOp(opid)
	return client.Compaction{ID: opid, Events: r.events, Result: r.result, Cancel: func() {
		_ = n.call(context.Background(), "operation_cancel", rpcArgs{Input: opid}, nil)
	}}, nil
}
func (n *NetworkClient) Usage(c context.Context, id string) ([]client.Usage, error) {
	var x []client.Usage
	e := n.one(c, "usage", id, rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) MCPStatus(c context.Context, id string) ([]mcp.Status, error) {
	var x []mcp.Status
	e := n.one(c, "mcp_status", id, rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) SetMCPEnabled(c context.Context, id, name string, b bool) error {
	return n.one(c, "mcp_set", id, rpcArgs{Name: name, Enabled: b}, nil)
}
func (n *NetworkClient) ListSubagents(c context.Context, id string) ([]client.Subagent, error) {
	var x []client.Subagent
	e := n.one(c, "subagents", id, rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) GetSubagent(c context.Context, id, worker string) (client.Subagent, error) {
	var x client.Subagent
	e := n.one(c, "subagent", id, rpcArgs{Worker: worker}, &x)
	return x, e
}
func (n *NetworkClient) MessageSubagent(c context.Context, id, worker, text string) error {
	return n.one(c, "subagent_message", id, rpcArgs{Worker: worker, Input: text}, nil)
}
func (n *NetworkClient) SteerSubagent(c context.Context, id, worker, text string) error {
	return n.one(c, "subagent_steer", id, rpcArgs{Worker: worker, Input: text}, nil)
}
func (n *NetworkClient) CancelSubagent(c context.Context, id, worker string) error {
	return n.one(c, "subagent_cancel", id, rpcArgs{Worker: worker}, nil)
}

var _ client.API = (*NetworkClient)(nil)
