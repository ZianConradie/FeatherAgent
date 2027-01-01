package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
var ErrResponseTooLarge = errors.New("gateway response exceeds configured limit")
var ErrRequestTooLarge = errors.New("gateway request exceeds configured limit")
var ErrWebSocketMessageTooLarge = errors.New("gateway WebSocket message exceeds configured limit")
var ErrSnapshotTooLarge = errors.New("gateway snapshot exceeds configured limit; bounded history recovery required")

type NetworkClient struct {
	BaseURL, Token string
	HTTP           *http.Client
	seq            atomic.Uint64
	mu             sync.Mutex
	endpointMu     sync.RWMutex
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

// SetEndpoint updates the gateway endpoint after deployment metadata changes.
// Each request snapshots URL and token together so reconnects never mix values.
func (n *NetworkClient) SetEndpoint(base, token string) {
	n.endpointMu.Lock()
	n.BaseURL, n.Token = strings.TrimRight(base, "/"), token
	n.endpointMu.Unlock()
}
func (n *NetworkClient) endpoint() (string, string) {
	n.endpointMu.RLock()
	defer n.endpointMu.RUnlock()
	return n.BaseURL, n.Token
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
	if len(body) > MaxRequestBytes {
		return ErrRequestTooLarge
	}
	base, token := n.endpoint()
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/rpc", bytes.NewReader(body))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := n.HTTP.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	var v response
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if readErr != nil {
		return readErr
	}
	if len(data) > MaxResponseBytes {
		return ErrResponseTooLarge
	}
	if e = json.Unmarshal(data, &v); e != nil {
		return e
	}
	if v.Version != Version || resp.StatusCode == http.StatusUpgradeRequired {
		return ErrProtocolVersion
	}
	if v.Error != nil {
		if v.Error.Code == "response_too_large" {
			return fmt.Errorf("%w: %s", ErrResponseTooLarge, v.Error.Message)
		}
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
	Session        string              `json:"session,omitempty"`
	Dir            string              `json:"dir,omitempty"`
	Input          string              `json:"input,omitempty"`
	Title          string              `json:"title,omitempty"`
	After          uint64              `json:"after,omitempty"`
	Turn           string              `json:"turn,omitempty"`
	Interaction    string              `json:"interaction,omitempty"`
	Answers        []string            `json:"answers,omitempty"`
	Scope          gateway.ConfigScope `json:"scope,omitempty"`
	Update         client.ConfigUpdate `json:"update,omitempty"`
	Name           string              `json:"name,omitempty"`
	File           string              `json:"file,omitempty"`
	Worker         string              `json:"worker,omitempty"`
	Enabled        bool                `json:"enabled,omitempty"`
	Offset         int                 `json:"offset,omitempty"`
	Limit          int                 `json:"limit,omitempty"`
	SearchScope    string              `json:"search_scope,omitempty"`
	CurrentSession string              `json:"current_session,omitempty"`
	ProjectDir     string              `json:"project_dir,omitempty"`
	SessionID      string              `json:"session_id,omitempty"`
	Around         string              `json:"around,omitempty"`
	Window         int                 `json:"window,omitempty"`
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
func (n *NetworkClient) Rename(c context.Context, id, title string) error {
	return n.call(c, "rename", rpcArgs{Session: id, Title: title}, nil)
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
	b, e := json.Marshal(envelope{Version: Version, ID: id, Op: op, Args: mustJSON(a)})
	if e != nil {
		return e
	}
	if len(b) > MaxRequestBytes {
		return ErrRequestTooLarge
	}
	base, token := n.endpoint()
	req, e := http.NewRequestWithContext(c, "POST", base+"/v1/rpc", bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := n.HTTP.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	var v response
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if readErr != nil {
		return readErr
	}
	if len(data) > MaxResponseBytes {
		return ErrResponseTooLarge
	}
	if e = json.Unmarshal(data, &v); e != nil {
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

		conn.SetReadLimit(MaxWebSocketMessageBytes)
		for {
			var v response
			if e = conn.ReadJSON(&v); e != nil {
				break
			}
			if v.ID == "error" {
				return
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
	base, token := n.endpoint()
	u, e := url.Parse(base + "/v1/events")
	if e != nil {
		return nil, nil, e
	}
	u.Scheme = map[string]string{"http": "ws", "https": "wss"}[u.Scheme]
	q := u.Query()
	q.Set("version", Version)
	q.Set("watch", id)
	q.Set("cursor", strconv.FormatUint(cursor, 10))
	u.RawQuery = q.Encode()
	return websocket.DefaultDialer.Dial(u.String(), http.Header{"Authorization": []string{"Bearer " + token}})
}
func (n *NetworkClient) dialEvents(ctx context.Context, id string, after uint64, presentation ...bool) (*websocket.Conn, *http.Response, error) {
	base, token := n.endpoint()
	u, e := url.Parse(base + "/v1/events")
	if e != nil {
		return nil, nil, e
	}
	u.Scheme = map[string]string{"http": "ws", "https": "wss"}[u.Scheme]
	q := u.Query()
	q.Set("version", Version)
	q.Set("session", id)
	q.Set("after", strconv.FormatUint(after, 10))
	if len(presentation) > 0 && presentation[0] {
		q.Set("presentation", "true")
	}
	u.RawQuery = q.Encode()
	h := http.Header{"Authorization": []string{"Bearer " + token}}
	return websocket.DefaultDialer.DialContext(ctx, u.String(), h)
}

func (n *NetworkClient) Subscribe(ctx context.Context, id string, after uint64) (*client.Subscription, error) {
	return n.subscribe(ctx, id, after, false)
}

func (n *NetworkClient) SubscribePresentation(ctx context.Context, id string, after uint64) (*client.Subscription, error) {
	return n.subscribe(ctx, id, after, true)
}

func (n *NetworkClient) subscribe(ctx context.Context, id string, after uint64, presentation bool) (*client.Subscription, error) {
	streamCtx, cancel := context.WithCancel(ctx)
	c, _, e := n.dialEvents(streamCtx, id, after, presentation)
	if e != nil {
		cancel()
		return nil, e
	}

	closeStream := func() {
		cancel()
		_ = c.Close()
	}

	stopClose := context.AfterFunc(streamCtx, func() {
		_ = c.Close()
	})

	success := false
	defer func() {
		if !success {
			stopClose()
			closeStream()
		}
	}()

	if e = c.SetReadDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return nil, e
	}

	var init response
	if e = c.ReadJSON(&init); e != nil {
		return nil, e
	}
	if init.Version != Version {
		return nil, ErrProtocolVersion
	}

	var p struct {
		Snapshot client.Snapshot `json:"snapshot"`
		Replay   []client.Event  `json:"replay"`
		Recovery bool            `json:"recovery_required"`
	}

	raw, _ := json.Marshal(init.Result)
	if e = json.Unmarshal(raw, &p); e != nil {
		return nil, e
	}

	if init.Error != nil {
		return nil, fmt.Errorf("%s: %s", init.Error.Code, init.Error.Message)
	}
	if init.ID == "recovery_required" {
		p.Recovery = true
	}
	if e = c.SetReadDeadline(time.Time{}); e != nil {
		return nil, e
	}
	if e = streamCtx.Err(); e != nil {
		return nil, e
	}

	ch := make(chan client.Event, 64)
	done := make(chan struct{})

	sub := client.NewRemoteSubscription(
		p.Snapshot, p.Replay, p.Recovery,
		ch, done, closeStream,
	)

	success = true

	go func() {
		defer close(done)
		defer close(ch)
		defer stopClose()
		defer closeStream()

		cursor := after
		if p.Snapshot.Sequence > cursor {
			cursor = p.Snapshot.Sequence
		}
		for _, ev := range p.Replay {
			if ev.Sequence > cursor {
				cursor = ev.Sequence
			}
		}

		c.SetReadLimit(MaxWebSocketMessageBytes)
		for {
			var v response
			if err := c.ReadJSON(&v); err != nil {
				if websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
					sub.RecoveryRequired = true
				}
				return
			}
			if v.ID == "recovery_required" {
				sub.RecoveryRequired = true
				return
			}
			if v.ID != "event" {
				continue
			}

			var ev client.Event
			raw, _ := json.Marshal(v.Result)
			if json.Unmarshal(raw, &ev) != nil || ev.Sequence <= cursor {
				continue
			}

			select {
			case ch <- ev:
				cursor = ev.Sequence
			case <-streamCtx.Done():
				return
			}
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
func (n *NetworkClient) EmergencyStopComputerUse(c context.Context, id string) error {
	return n.one(c, "computer_use_emergency_stop", id, rpcArgs{}, nil)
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
func (n *NetworkClient) StartGoal(c context.Context, id, objective string) error {
	return n.one(c, "goal_start", id, rpcArgs{Input: objective}, nil)
}
func (n *NetworkClient) GoalStatus(c context.Context, id string) (*client.Goal, error) {
	var x *client.Goal
	e := n.one(c, "goal_status", id, rpcArgs{}, &x)
	return x, e
}
func (n *NetworkClient) StopGoal(c context.Context, id string) error {
	return n.one(c, "goal_stop", id, rpcArgs{}, nil)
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
func (n *NetworkClient) HistoryPage(c context.Context, id string, offset, limit int) (client.HistoryPage, error) {
	return n.boundedHistoryPage(c, id, offset, limit, false)
}

var _ client.PagedHistoryAPI = (*NetworkClient)(nil)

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

var _ client.API = (*NetworkClient)(nil)

func (n *NetworkClient) SearchTranscript(ctx context.Context, o client.SearchOptions) ([]client.SearchMatch, error) {
	var x []client.SearchMatch
	e := n.call(ctx, "search_transcript", rpcArgs{Input: o.Query, SearchScope: o.Scope, CurrentSession: o.CurrentSession, ProjectDir: o.ProjectDir, SessionID: o.SessionID, Around: o.Around, Window: o.Window, Limit: o.Limit}, &x)
	return x, e
}

var _ client.TranscriptSearchAPI = (*NetworkClient)(nil)

func (n *NetworkClient) TranscriptPreview(ctx context.Context, id string, limit int) ([]client.HistoryRecord, error) {
	var out []client.HistoryRecord
	err := n.one(ctx, "transcript_preview", id, rpcArgs{Limit: limit}, &out)
	return out, err
}

var _ client.TranscriptPreviewAPI = (*NetworkClient)(nil)

func (n *NetworkClient) HistoryPageBefore(c context.Context, id string, end, limit int) (client.HistoryPage, error) {
	return n.boundedHistoryPage(c, id, end, limit, true)
}

var _ client.BackwardHistoryAPI = (*NetworkClient)(nil)
