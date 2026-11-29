package pages

import "testing"

func TestBuildLimit(t *testing.T) {
	got, err := Build([]Item{{ID: "a"}, {ID: "b"}}, "", 1)
	if err != nil || len(got.Items) != 1 || got.NextCursor != "a" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}
