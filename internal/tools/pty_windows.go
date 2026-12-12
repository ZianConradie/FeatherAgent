//go:build windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/UserExistsError/conpty"
	"golang.org/x/sys/windows"
)

func setupPTY(*exec.Cmd) (*os.File, func(), error) {
	return nil, nil, fmt.Errorf("use the ConPTY ManagedProcess adapter")
}

// conptyManagedProcess owns a ConPTY session and its output-draining goroutine.
type conptyManagedProcess struct {
	cmd                                        *exec.Cmd
	mu                                         sync.Mutex
	cp                                         *conpty.ConPty
	job                                        windows.Handle
	input                                      *conptyInput
	outR, outW                                 *os.File
	drainDone                                  chan struct{}
	waitDone                                   chan struct{}
	started, waitStarted, waitComplete, closed bool
	code                                       int
	waitErr                                    error
	drainErr                                   error
	cancelErr                                  error
	cleanupOnce                                sync.Once
	cleanupErr                                 error
}
type conptyInput struct{ cp *conpty.ConPty }

func (w *conptyInput) Write(p []byte) (int, error) { return w.cp.Write(p) }
func (w *conptyInput) Close() error                { return nil } // stdin close must not terminate the shared session

func newConPTYManagedProcess(cmd *exec.Cmd) *conptyManagedProcess {
	return &conptyManagedProcess{cmd: cmd, waitDone: make(chan struct{})}
}
func (p *conptyManagedProcess) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started {
		return errors.New("process already started")
	}
	if p.closed {
		return os.ErrClosed
	}
	if !conpty.IsConPtyAvailable() {
		return conpty.ErrConPtyUnsupported
	}
	args := append([]string{p.cmd.Path}, p.cmd.Args[1:]...)
	for i := range args {
		args[i] = windowsQuoteArg(args[i])
	}
	cp, err := conpty.Start(strings.Join(args, " "), conpty.ConPtyWorkDir(p.cmd.Dir), conpty.ConPtyEnv(p.cmd.Env))
	if err != nil {
		return fmt.Errorf("ConPTY startup: %w", err)
	}
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		_ = cp.Close()
		return fmt.Errorf("CreateJobObject (ConPTY pid %d): %w", cp.Pid(), err)
	}
	if err = assignProcessToJob(h, cp.Pid()); err != nil {
		closeErr := windows.CloseHandle(h)
		processHandle, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(cp.Pid()))
		var killErr error
		if openErr != nil {
			killErr = fmt.Errorf("OpenProcess for ConPTY cleanup: %w", openErr)
		} else {
			killErr = windows.TerminateProcess(processHandle, 1)
			_ = windows.CloseHandle(processHandle)
		}
		cpErr := cp.Close()
		return fmt.Errorf("%w (CloseHandle job after assignment failure: %v; terminate ConPTY process: %v; ConPTY.Close: %v)", err, closeErr, killErr, cpErr)
	}
	r, w, err := os.Pipe()
	if err != nil {
		closeErr := windows.CloseHandle(h)
		cpErr := cp.Close()
		return fmt.Errorf("os.Pipe for ConPTY output: %w (CloseHandle: %v; ConPTY.Close: %v)", err, closeErr, cpErr)
	}
	p.cp, p.job, p.outR, p.outW, p.input = cp, h, r, w, &conptyInput{cp: cp}
	p.drainDone = make(chan struct{})
	p.started = true
	go func() {
		defer close(p.drainDone)
		buf := make([]byte, 4096)
		for {
			n, e := cp.Read(buf)
			if n > 0 {
				if _, x := w.Write(buf[:n]); x != nil {
					p.setDrainErr(fmt.Errorf("ConPTY output pipe Write: %w", x))
					return
				}
			}
			if e != nil {
				if !isConPTYOutputEOF(e) && !p.processExited() {
					p.setDrainErr(fmt.Errorf("ConPTY Read: %w", e))
				}
				return
			}
		}
	}()
	return nil
}

// ConPTY closes its output pipe when the child exits. Windows reports that
// normal end-of-stream as ERROR_BROKEN_PIPE (and, on some paths, ERROR_PIPE_NOT_CONNECTED).
func isConPTYOutputEOF(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED)
}

func (p *conptyManagedProcess) Resize(width, height int) error {
	p.mu.Lock()
	cp := p.cp
	p.mu.Unlock()
	if cp == nil {
		return errors.New("process not started")
	}
	return cp.Resize(width, height)
}
func (p *conptyManagedProcess) OutputFile() *os.File { p.mu.Lock(); defer p.mu.Unlock(); return p.outR }
func (p *conptyManagedProcess) PID() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started || p.cp == nil {
		return 0
	}
	return p.cp.Pid()
}
func (p *conptyManagedProcess) StdinPipe() (io.WriteCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started {
		return nil, errors.New("process not started")
	}
	return p.input, nil
}
func (p *conptyManagedProcess) Wait() (int, error) {
	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return 0, errors.New("process not started")
	}
	if p.waitStarted {
		done := p.waitDone
		p.mu.Unlock()
		<-done
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.code, p.waitErr
	}
	p.waitStarted = true
	cp := p.cp
	p.mu.Unlock()
	code, err := cp.Wait(context.Background())
	p.mu.Lock()
	p.code = int(code)
	if err != nil {
		p.waitErr = fmt.Errorf("ConPTY Wait (pid %d): %w", cp.Pid(), err)
	} else if code != 0 {
		p.waitErr = processExitError{code: int(code), cause: fmt.Errorf("process exited with code %d", code)}
	}
	p.mu.Unlock()
	p.mu.Lock()
	p.waitComplete = true
	p.mu.Unlock()
	close(p.waitDone)
	return int(code), p.waitErr
}
func (p *conptyManagedProcess) Cancel() error {
	p.mu.Lock()
	h := p.job
	p.mu.Unlock()
	if h == 0 {
		return nil
	}
	if err := windows.TerminateJobObject(h, 1); err != nil {
		return fmt.Errorf("TerminateJobObject (ConPTY pid %d): %w", p.PID(), err)
	}
	return nil
}
func (p *conptyManagedProcess) processExited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitStarted && p.waitDone != nil && p.waitComplete
}

func (p *conptyManagedProcess) setDrainErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.drainErr == nil {
		p.drainErr = err
	}
}
func (p *conptyManagedProcess) addCleanupErr(op string, err error) {
	if err == nil {
		return
	}
	if p.cleanupErr == nil {
		p.cleanupErr = fmt.Errorf("%s: %w", op, err)
	} else {
		p.cleanupErr = fmt.Errorf("%v; %s: %w", p.cleanupErr, op, err)
	}
}
func (p *conptyManagedProcess) Cleanup() error {
	p.cleanupOnce.Do(func() {
		p.mu.Lock()
		if !p.started {
			p.closed = true
			p.mu.Unlock()
			return
		}
		cp, h, w, r, drain := p.cp, p.job, p.outW, p.outR, p.drainDone
		p.job = 0
		p.closed = true
		p.mu.Unlock()
		// The reader must remain active while ClosePseudoConsole emits its final output.
		if cp != nil {
			if err := cp.Close(); err != nil {
				p.addCleanupErr("ConPTY Close", err)
			}
		}
		if w != nil {
			if err := w.Close(); err != nil {
				p.addCleanupErr("ConPTY output pipe writer Close", err)
			}
		}
		if drain != nil {
			<-drain
		}
		p.mu.Lock()
		if p.drainErr != nil {
			p.addCleanupErr("ConPTY output drain", p.drainErr)
		}
		p.mu.Unlock()
		if r != nil {
			if err := r.Close(); err != nil {
				p.addCleanupErr("ConPTY output pipe reader Close", err)
			}
		}
		if h != 0 {
			if err := windows.CloseHandle(h); err != nil {
				p.addCleanupErr("CloseHandle (ConPTY job object)", err)
			}
		}
	})
	return p.cleanupErr
}

func setupPTYCommand(cmd *exec.Cmd) (*conpty.ConPty, *os.File, func(), error) {
	p := newConPTYManagedProcess(cmd)
	if err := p.Start(); err != nil {
		return nil, nil, nil, err
	}
	return p.cp, p.outR, func() { _ = p.Cleanup() }, nil
}
func windowsQuoteArg(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range s {
		if r == '\\' {
			slashes++
			continue
		}
		if r == '"' {
			b.WriteString(strings.Repeat("\\", slashes*2+1))
			b.WriteRune(r)
			slashes = 0
			continue
		}
		b.WriteString(strings.Repeat("\\", slashes))
		slashes = 0
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat("\\", slashes*2))
	b.WriteByte('"')
	return b.String()
}

var _ ManagedProcess = (*conptyManagedProcess)(nil)
