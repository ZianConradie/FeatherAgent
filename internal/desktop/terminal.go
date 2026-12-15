package desktop

// terminalProcess is a native pseudo-terminal session used by the desktop
// personal terminal. Implementations own their platform handles and make Close
// idempotent so the reader goroutine and StopPersonalTerminal can race safely.
type terminalProcess interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Close() error
}
