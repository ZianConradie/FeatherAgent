package tools

import (
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/rtk"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/web"
)

// NewSystemRegistry creates one shared process manager and filesystem baseline store.
// An optional RTK path selects the stripped-down companion binary; when the
// path is empty the compressor searches the environment.
func NewSystemRegistry(workDir string, rtkPath ...string) (*agent.Registry, *FileSystem, *ProcessManager, error) {
	fs, err := NewFileSystem(workDir)
	if err != nil {
		return nil, nil, nil, err
	}
	path := ""
	if len(rtkPath) > 0 {
		path = rtkPath[0]
	}
	registry, fs, manager, err := NewSystemRegistryWithFS(workDir, fs, NewProcessManager(), path)
	if err != nil {
		return nil, nil, nil, err
	}
	return registry, fs, manager, nil
}

// NewSystemRegistryWithFS builds the standard file/process tool set around an
// existing filesystem and process manager. Subagents pass a forked filesystem
// and a child process manager so locks are shared while read dedup and process
// ownership remain independent.
func NewSystemRegistryWithFS(workDir string, fs *FileSystem, manager *ProcessManager, rtkPath string) (*agent.Registry, *FileSystem, *ProcessManager, error) {
	if fs == nil {
		var err error
		fs, err = NewFileSystem(workDir)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if manager == nil {
		manager = NewProcessManager()
	}
	terminal := &TerminalTool{WorkDir: workDir, Shell: configuredShell(), Manager: manager, Enabled: true, RTK: rtk.New(rtkPath)}
	registry, err := agent.NewRegistry(terminal, &ProcessTool{Manager: manager}, &ReadFileTool{FS: fs}, &EditFileTool{FS: fs}, &WriteFileTool{FS: fs})
	if err != nil {
		return nil, nil, nil, err
	}
	return registry, fs, manager, nil
}

// NewFileRegistry preserves the filesystem-only registration entry point.
func NewFileRegistry(workDir string) (*agent.Registry, *FileSystem, error) {
	registry, fs, _, err := NewSystemRegistry(workDir)
	return registry, fs, err
}

// Milestone7Tools wires the web, memory, skills, todo, clarification and recall tools.
// Backends may be unavailable; their tools then return actionable errors.
type Milestone7Tools struct {
	FS             *FileSystem
	WorkDir        string
	Skills         *skills.Manager
	Clarifications *interaction.Broker
	Searcher       web.Searcher
	Fetcher        web.PageFetcher
	Extractor      web.Extractor
	ApproveSkill   SkillApprove
	CacheTTL       time.Duration
	// Todo overrides the default legacy project checklist with an
	// independently owned session/agent checklist.
	Todo *TodoTool
	// Recall provides historical record retrieval from the session archive.
	Recall *RecallTool
	// ArchiveSession provides persistent session archive storage.
	ArchiveSession *archive.ArchiveSession
	// CurrentSessionID is the ID of the current session for access control.
	CurrentSessionID string
}

func RegisterMilestone7(registry *agent.Registry, options Milestone7Tools) error {
	if registry == nil {
		return nil
	}
	todo := options.Todo
	if todo == nil {
		var err error
		todo, err = NewTodoTool(options.WorkDir)
		if err != nil {
			return err
		}
	}
	cache := NewWebCache(options.CacheTTL)
	for _, tool := range []agent.Tool{
		&WebSearchTool{Searcher: options.Searcher, Cache: cache},
		&WebFetchTool{Fetcher: options.Fetcher, Extractor: options.Extractor, Cache: cache},
		&MemoryTool{FS: options.FS},
		&SkillTool{Manager: options.Skills, Approve: options.ApproveSkill},
		todo,
		&AskUserTool{Broker: options.Clarifications},
	} {
		if err := registry.Register(tool); err != nil {
			return err
		}
	}
	// Recall is opt-in and only advertised when an archive dependency exists.
	if options.ArchiveSession != nil {
		recall := NewRecallTool(options.ArchiveSession, options.CurrentSessionID)
		if err := registry.Register(recall); err != nil {
			return err
		}
	} else if options.Recall != nil {
		if err := registry.Register(options.Recall); err != nil {
			return err
		}
	}
	return nil
}
