package evaluation

import (
	"fmt"
	"io"
	"os"
	"sync"
)

const maxProcessLogBytes = 4 * 1024 * 1024

type boundedLog struct {
	mu        sync.Mutex
	file      *os.File
	limit     int64
	written   int64
	truncated bool
}

func newBoundedLog(path string, limit int64) (*boundedLog, error) {
	if limit < 1 {
		return nil, fmt.Errorf("evaluation log limit is invalid")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return &boundedLog{file: file, limit: limit}, nil
}

func (log *boundedLog) Write(value []byte) (int, error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	want := len(value)
	remaining := log.limit - log.written
	if remaining <= 0 {
		log.truncated = true
		return want, nil
	}
	write := value
	if int64(len(write)) > remaining {
		write = write[:remaining]
		log.truncated = true
	}
	written, err := log.file.Write(write)
	log.written += int64(written)
	if err != nil {
		return written, err
	}
	if written != len(write) {
		return written, io.ErrShortWrite
	}
	return want, nil
}

func (log *boundedLog) Bytes() ([]byte, error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	if err := log.file.Sync(); err != nil {
		return nil, err
	}
	if _, err := log.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(log.file, log.limit+1))
}

func (log *boundedLog) Truncated() bool {
	log.mu.Lock()
	defer log.mu.Unlock()
	return log.truncated
}

func (log *boundedLog) Close() error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.truncated {
		_, _ = log.file.WriteString("\n[domainry-evaluation: log truncated]\n")
	}
	if err := log.file.Sync(); err != nil {
		_ = log.file.Close()
		return err
	}
	return log.file.Close()
}
