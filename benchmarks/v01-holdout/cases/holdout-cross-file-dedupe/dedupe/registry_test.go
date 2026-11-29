package dedupe

import "testing"

func TestRegistrySequential(t *testing.T) {
	registry := New(NewMemoryStore(), SHA256Hasher{})
	first, _ := registry.Accept("a")
	second, _ := registry.Accept("a")
	if !first || second {
		t.Fatalf("accepted=(%v,%v)", first, second)
	}
}
