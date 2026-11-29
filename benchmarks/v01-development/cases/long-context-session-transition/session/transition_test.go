package session

import "testing"

func TestTerminalState(t *testing.T) {
	if err := ValidateTransition(Completed, Running); err == nil {
		t.Fatal("completed session resumed")
	}
}
