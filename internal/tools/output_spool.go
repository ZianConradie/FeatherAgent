package tools

import (
	"errors"
	"io"
	"os"
	"sync"
)

type outputSpool struct {
	mu        sync.Mutex
	file      *os.File
	path      string
	prefix    []byte
	limit     int
	size      int64
	truncated bool
	closed    bool
}

func newOutputSpool() (*outputSpool, error) {
	file, err := os.CreateTemp("", "featheragent-output-*.log")
	if err != nil {
		return nil, err
	}
	return &outputSpool{file: file, path: file.Name(), limit: maxProcessOutput}, nil
}

func (s *outputSpool) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, os.ErrClosed
	}
	n, err := s.file.Write(data)
	s.size += int64(n)
	remaining := s.limit - len(s.prefix)
	if remaining > 0 {
		keep := n
		if keep > remaining {
			keep = remaining
		}
		s.prefix = append(s.prefix, data[:keep]...)
	}
	if n > remaining {
		s.truncated = true
	}
	return n, err
}

func (s *outputSpool) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.prefix)
}

func (s *outputSpool) Truncated() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.truncated
}

func (s *outputSpool) Size() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size
}

func (s *outputSpool) Path() string { return s.path }

func (s *outputSpool) ReadAt(offset int64, limit int) ([]byte, int64, error) {
	if offset < 0 || limit < 1 {
		return nil, offset, errors.New("invalid output range")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		if err := s.file.Sync(); err != nil {
			return nil, offset, err
		}
	}
	file, err := os.Open(s.path)
	if err != nil {
		return nil, offset, err
	}
	defer file.Close()
	data := make([]byte, limit)
	n, readErr := file.ReadAt(data, offset)
	if readErr != nil && readErr != io.EOF {
		return nil, offset, readErr
	}
	return data[:n], offset + int64(n), nil
}

func (s *outputSpool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if err := s.file.Sync(); err != nil {
		_ = s.file.Close()
		return err
	}
	return s.file.Close()
}

func (s *outputSpool) Remove() error {
	closeErr := s.Close()
	removeErr := os.Remove(s.path)
	if os.IsNotExist(removeErr) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}
