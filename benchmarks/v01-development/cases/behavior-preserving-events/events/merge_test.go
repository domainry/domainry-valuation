package events

import "testing"

func TestMergeDeduplicates(t *testing.T) {
	got := Merge([]Event{{ID: "a", Revision: 1}}, []Event{{ID: "a", Revision: 1}})
	if len(got) != 1 {
		t.Fatalf("len=%d", len(got))
	}
}
