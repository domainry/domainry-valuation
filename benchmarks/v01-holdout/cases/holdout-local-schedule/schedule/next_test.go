package schedule

import (
	"testing"
	"time"
)

func TestNextBeforeAnchor(t *testing.T) {
	anchor := time.Unix(100, 0)
	got, err := Next(anchor, time.Unix(99, 0), time.Minute)
	if err != nil || !got.Equal(anchor) {
		t.Fatalf("got=%v err=%v", got, err)
	}
}
