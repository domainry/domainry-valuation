package queue

import "testing"

func TestApplyAcknowledges(t *testing.T) {
	got, err := Apply([]Record{{ID: "a", Status: "pending"}}, Receipt{ID: "r1", RecordID: "a"})
	if err != nil || got[0].Status != "acknowledged" {
		t.Fatalf("records=%+v err=%v", got, err)
	}
}
