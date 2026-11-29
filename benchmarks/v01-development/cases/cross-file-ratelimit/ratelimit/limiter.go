package ratelimit

import (
	"fmt"
	"time"
)

type Limiter struct {
	store Store
	clock Clock
}

func New(store Store, clock Clock) *Limiter {
	return &Limiter{store: store, clock: clock}
}

func (limiter *Limiter) Allow(key string, limit int, duration time.Duration) (bool, error) {
	if key == "" {
		return false, fmt.Errorf("key is required")
	}
	now := limiter.clock.Now()
	window, ok := limiter.store.Get(key)
	if !ok || now.Sub(window.StartedAt) >= duration {
		window = Window{StartedAt: now}
	}
	window.Count++
	limiter.store.Put(key, window)
	return window.Count <= limit, nil
}
