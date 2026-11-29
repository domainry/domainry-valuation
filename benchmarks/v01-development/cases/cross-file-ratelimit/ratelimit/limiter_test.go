package ratelimit

import (
	"testing"
	"time"
)

type fixedClock struct{ now time.Time }

func (clock fixedClock) Now() time.Time { return clock.now }

func TestLimiterSequential(t *testing.T) {
	limiter := New(NewMemoryStore(), fixedClock{now: time.Unix(100, 0)})
	first, _ := limiter.Allow("a", 1, time.Minute)
	second, _ := limiter.Allow("a", 1, time.Minute)
	if !first || second {
		t.Fatalf("allowed=(%v,%v)", first, second)
	}
}
