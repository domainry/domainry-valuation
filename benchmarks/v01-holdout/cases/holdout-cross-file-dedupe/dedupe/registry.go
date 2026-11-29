package dedupe

import "fmt"

type Registry struct {
	store  Store
	hasher Hasher
}

func New(store Store, hasher Hasher) *Registry { return &Registry{store: store, hasher: hasher} }

func (registry *Registry) Accept(payload string) (bool, error) {
	if payload == "" {
		return false, fmt.Errorf("payload is required")
	}
	key := registry.hasher.Sum(payload)
	if registry.store.Seen(key) {
		return false, nil
	}
	registry.store.Remember(key)
	return true, nil
}
