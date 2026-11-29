package session

import "fmt"

type State string

const (
	Pending   State = "pending"
	Running   State = "running"
	Paused    State = "paused"
	Completed State = "completed"
	Failed    State = "failed"
)

func ValidateTransition(current, next State) error {
	if current == next {
		return nil
	}
	if current == Completed || current == Failed {
		return fmt.Errorf("terminal session")
	}
	if next == Running || next == Completed || next == Failed || next == Paused {
		return nil
	}
	return fmt.Errorf("invalid transition")
}
