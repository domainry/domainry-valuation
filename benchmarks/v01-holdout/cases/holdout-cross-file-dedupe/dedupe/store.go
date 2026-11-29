package dedupe

import "sync"

type Store interface {
	Seen(string) bool
	Remember(string)
}

type MemoryStore struct {
	mu   sync.RWMutex
	seen map[string]bool
}

func NewMemoryStore() *MemoryStore { return &MemoryStore{seen: map[string]bool{}} }

func (store *MemoryStore) Seen(key string) bool {
	store.mu.RLock()
	defer store.mu.RUnlock()
	return store.seen[key]
}

func (store *MemoryStore) Remember(key string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.seen[key] = true
}
