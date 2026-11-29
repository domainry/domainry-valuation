package redirectsafe

import "testing"

func TestResolveRelative(t *testing.T) {
	got, err := Resolve("https://app.example.test/start", "/next")
	if err != nil || got.Path != "/next" {
		t.Fatalf("got=%v err=%v", got, err)
	}
}
