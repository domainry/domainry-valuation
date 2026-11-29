package config

import "testing"

func TestResolveDefaultsAndFile(t *testing.T) {
	got := Resolve(map[string]string{"mode": "safe"}, map[string]string{"mode": "fast"}, nil)
	if got["mode"] != "fast" {
		t.Fatalf("mode=%q", got["mode"])
	}
}
