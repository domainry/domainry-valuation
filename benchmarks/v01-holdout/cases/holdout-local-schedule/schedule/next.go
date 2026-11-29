package schedule

import (
	"fmt"
	"time"
)

func Next(anchor, after time.Time, interval time.Duration) (time.Time, error) {
	if interval < 0 {
		return time.Time{}, fmt.Errorf("interval must not be negative")
	}
	if after.Before(anchor) {
		return anchor, nil
	}
	elapsed := after.Sub(anchor)
	return anchor.Add(elapsed / interval * interval), nil
}
