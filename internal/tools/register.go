package tools

import (
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/rtk"
)

// NewSystemRegistry creates one shared process manager and filesystem baseline store.
// An optional RTK path selects the stripped-down companion binary; when the
// path is empty the compressor searches the environment.
func NewSystemRegistry(workDir string, rtkPath ...string) (*agent.Registry, *FileSystem, *ProcessManager, error) {
	fs, err := NewFileSystem(workDir)
	if err != nil {
		return nil, nil, nil, err
	}
	manager := NewProcessManager()
	path := ""
	if len(rtkPath) > 0 {
		path = rtkPath[0]
	}
	terminal := &TerminalTool{WorkDir: workDir, Manager: manager, Enabled: true, RTK: rtk.New(path)}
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
