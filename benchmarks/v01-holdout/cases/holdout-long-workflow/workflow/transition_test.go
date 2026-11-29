package workflow

import "testing"

func TestTerminal(t *testing.T) {
	if err := Validate(Succeeded, Leased); err == nil {
		t.Fatal("succeeded workflow resumed")
	}
}
