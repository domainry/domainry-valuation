package ratelimit

import (
	"sync"
	"time"
)

type Window struct {
	StartedAt time.Time
	Count     int
}

type Store interface {
	Get(key string) (Window, bool)
	Put(key string, value Window)
}

type MemoryStore struct {
	mu      sync.RWMutex
	windows map[string]Window
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{windows: map[string]Window{}}
}

func (store *MemoryStore) Get(key string) (Window, bool) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	window, ok := store.windows[key]
	return window, ok
}

func (store *MemoryStore) Put(key string, value Window) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.windows[key] = value
}
