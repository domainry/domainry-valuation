package workflow

import "fmt"

type State string

const (
	Queued    State = "queued"
	Leased    State = "leased"
	Waiting   State = "waiting"
	Succeeded State = "succeeded"
	Failed    State = "failed"
	Cancelled State = "cancelled"
)

func Validate(current, next State) error {
	if current == next {
		return nil
	}
	if current == Succeeded || current == Failed || current == Cancelled {
		return fmt.Errorf("terminal workflow")
	}
	if next == Leased || next == Waiting || next == Succeeded || next == Failed || next == Cancelled {
		return nil
	}
	return fmt.Errorf("invalid transition")
}
