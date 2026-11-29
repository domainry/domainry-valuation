package outbox

import "testing"

func TestConfirm(t *testing.T) {
	got, err := Confirm([]Message{{ID: "m", State: "pending"}}, Receipt{ID: "r", MessageID: "m"})
	if err != nil || got[0].State != "delivered" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}
