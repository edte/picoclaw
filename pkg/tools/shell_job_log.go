package tools

import (
	"io"
	"os"
	"strings"
	"sync"
)

const (
	shellJobLogLimit = 8 << 20
	shellJobLogCarry = 32 << 10
)

// shellJobLog writes output as it arrives and bounds the size of the file.
// Compaction keeps the same file open so a running tail can keep following it.
type shellJobLog struct {
	file    *os.File
	mu      sync.Mutex
	size    int64
	rotated bool
}

func (l *shellJobLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	n := len(p)
	if n > shellJobLogLimit {
		p = p[n-shellJobLogLimit:]
	}
	room := int64(shellJobLogLimit - len(p))
	if l.size > room {
		if err := l.compact(min(room, shellJobLogCarry)); err != nil {
			return 0, err
		}
	}
	if len(p) < n {
		l.rotated = true
	}
	written, err := l.file.Write(p)
	l.size += int64(written)
	if err != nil {
		return written, err
	}
	return n, nil
}

func (l *shellJobLog) compact(keep int64) error {
	tail := make([]byte, keep)
	if keep > 0 {
		if _, err := l.file.ReadAt(tail, l.size-keep); err != nil {
			return err
		}
	}
	if err := l.file.Truncate(0); err != nil {
		return err
	}
	l.size = 0
	l.rotated = true
	if _, err := l.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	written, err := l.file.Write(tail)
	l.size = int64(written)
	return err
}

func (l *shellJobLog) tail(limit int64) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	file, err := os.Open(l.file.Name())
	if err != nil {
		return "", err
	}
	defer file.Close()
	if _, err := file.Seek(max(0, l.size-limit), io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(file, limit))
	return strings.ToValidUTF8(string(data), "�"), err
}
