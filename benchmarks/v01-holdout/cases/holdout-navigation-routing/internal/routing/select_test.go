package routing

import "testing"

func TestSelectEnabled(t *testing.T) {
	got, err := Select([]Route{{ID: "off"}, {ID: "on", Enabled: true}}, "", "")
	if err != nil || got.ID != "on" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}
