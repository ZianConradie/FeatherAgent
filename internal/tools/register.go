package tools

import (
	"github.com/featheragent/featheragent/internal/agent"
)

// NewSystemRegistry creates one shared process manager and filesystem baseline store.
func NewSystemRegistry(workDir string) (*agent.Registry, *FileSystem, *ProcessManager, error) {
	fs, err := NewFileSystem(workDir)
	if err != nil {
		return nil, nil, nil, err
	}
	manager := NewProcessManager()
	registry, err := agent.NewRegistry(&TerminalTool{WorkDir: workDir, Manager: manager}, &ProcessTool{Manager: manager}, &ReadFileTool{FS: fs}, &EditFileTool{FS: fs}, &WriteFileTool{FS: fs})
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
