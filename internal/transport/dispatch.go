package transport

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"io"
	"net/http"
)

type arguments struct {
	Session        string              `json:"session"`
	Dir            string              `json:"dir,omitempty"`
	Input          string              `json:"input,omitempty"`
	Title          string              `json:"title,omitempty"`
	After          uint64              `json:"after,omitempty"`
	Offset         int                 `json:"offset,omitempty"`
	Limit          int                 `json:"limit,omitempty"`
	Turn           string              `json:"turn,omitempty"`
	Interaction    string              `json:"interaction,omitempty"`
	Answers        []string            `json:"answers,omitempty"`
	Scope          gateway.ConfigScope `json:"scope,omitempty"`
	Update         client.ConfigUpdate `json:"update,omitempty"`
	Name           string              `json:"name,omitempty"`
	File           string              `json:"file,omitempty"`
	Worker         string              `json:"worker,omitempty"`
	Enabled        bool                `json:"enabled,omitempty"`
	SearchScope    string              `json:"search_scope,omitempty"`
	CurrentSession string              `json:"current_session,omitempty"`
	ProjectDir     string              `json:"project_dir,omitempty"`
	SessionID      string              `json:"session_id,omitempty"`
	Around         string              `json:"around,omitempty"`
	Window         int                 `json:"window,omitempty"`
}

func (s *Server) dispatch(r *http.Request, q envelope) (any, error) {
	var a arguments
	if len(q.Args) > 0 {
		d := json.NewDecoder(&reader{b: q.Args})
		d.DisallowUnknownFields()
		if e := d.Decode(&a); e != nil {
			return nil, e
		}
	}
	c := r.Context()
	switch q.Op {
	case "operation_cancel":
		if raw, ok := operations.Load(a.Input); ok {
			o := raw.(*operation)
			if o.cancel != nil {
				o.cancel()
			}
			return nil, nil
		}
		return nil, errors.New("operation not found")
	case "create":
		return s.API.Create(c, a.Dir)
	case "resume":
		return s.API.Resume(c, a.Session)
	case "list":
		return s.API.List(c)
	case "rename":
		return nil, s.API.Rename(c, a.Session, a.Title)
	case "close":
		return nil, s.API.Close(c, a.Session)
	case "start":
		t, e := s.API.Start(c, a.Session, a.Input)
		if e == nil {
			s.ownOperation(q.ID, &t, nil)
		}
		return map[string]string{"operation_id": q.ID}, e
	case "cancel":
		return nil, s.API.Cancel(c, a.Session)
	case "queue":
		return nil, s.API.Queue(c, a.Session, a.Input)
	case "pause_queue":
		return nil, s.API.PauseQueue(c, a.Session)
	case "resume_queue":
		return nil, s.API.ResumeQueue(c, a.Session)
	case "clear_queue":
		return nil, s.API.ClearQueue(c, a.Session)
	case "steer":
		return nil, s.API.Steer(c, a.Session, a.Input)
	case "goal_start":
		return nil, s.API.StartGoal(c, a.Session, a.Input)
	case "goal_status":
		return s.API.GoalStatus(c, a.Session)
	case "goal_stop":
		return nil, s.API.StopGoal(c, a.Session)
	case "side_question":
		return s.API.SideQuestion(c, a.Session, a.Input)
	case "provider_health":
		return s.API.ProviderHealth(c, a.Session)
	case "pending_interactions":
		return s.API.PendingInteractions(c, a.Session)
	case "respond_interaction":
		return nil, s.API.RespondInteraction(c, a.Session, a.Turn, a.Interaction, a.Answers)
	case "history":
		return s.API.History(c, a.Session)
	case "search_transcript":
		searchable, ok := s.API.(client.TranscriptSearchAPI)
		if !ok {
			return nil, errors.New("transcript search unavailable")
		}
		return searchable.SearchTranscript(c, client.SearchOptions{Query: a.Input, Scope: a.SearchScope, CurrentSession: a.CurrentSession, ProjectDir: a.ProjectDir, SessionID: a.SessionID, Around: a.Around, Window: a.Window, Limit: a.Limit})
	case "transcript_preview":
		preview, ok := s.API.(client.TranscriptPreviewAPI)
		if !ok {
			return nil, errors.New("transcript preview unavailable")
		}
		return preview.TranscriptPreview(c, a.Session, a.Limit)
	case "history_chunk":
		return s.historyChunk(c, a)
	case "history_page_before":
		paged, ok := s.API.(client.BackwardHistoryAPI)
		if !ok {
			return nil, errors.New("backward history unavailable")
		}
		return paged.HistoryPageBefore(c, a.Session, a.Offset, a.Limit)
	case "history_page":
		paged, ok := s.API.(client.PagedHistoryAPI)
		if !ok {
			return nil, errors.New("paged history unavailable")
		}
		return paged.HistoryPage(c, a.Session, a.Offset, a.Limit)
	case "config":
		return s.API.Config(c, a.Session, a.Scope)
	case "update_config":
		return nil, s.API.UpdateConfig(c, a.Session, a.Update)
	case "list_skills":
		return s.API.ListSkills(c, a.Session)
	case "read_skill":
		return s.API.ReadSkill(c, a.Session, a.Name, a.File)
	case "invoke_skill":
		t, e := s.API.InvokeSkill(c, a.Session, a.Name, a.Input)
		if e == nil {
			s.ownOperation(q.ID, &t, nil)
		}
		return struct {
			OperationID string `json:"operation_id"`
		}{q.ID}, e
	case "compact":
		t, e := s.API.Compact(c, a.Session)
		if e == nil {
			s.ownOperation(q.ID, nil, &t)
		}
		return struct {
			OperationID string `json:"operation_id"`
		}{q.ID}, e
	case "usage":
		return s.API.Usage(c, a.Session)
	case "mcp_status":
		return s.API.MCPStatus(c, a.Session)
	case "mcp_set":
		return nil, s.API.SetMCPEnabled(c, a.Session, a.Name, a.Enabled)
	case "subagents":
		return s.API.ListSubagents(c, a.Session)
	case "subagent":
		return s.API.GetSubagent(c, a.Session, a.Worker)
	case "subagent_message":
		return nil, s.API.MessageSubagent(c, a.Session, a.Worker, a.Input)
	case "subagent_steer":
		return nil, s.API.SteerSubagent(c, a.Session, a.Worker, a.Input)
	case "subagent_cancel":
		return nil, s.API.CancelSubagent(c, a.Session, a.Worker)
	default:
		return nil, errors.New("unknown operation")
	}
}

type reader struct{ b []byte }

func (r *reader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}

var _ = context.Canceled
