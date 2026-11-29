package pathsafe

import (
	"path/filepath"
	"testing"
)

func TestResolveChild(t *testing.T) {
	root := t.TempDir()
	got, err := Resolve(root, "data.txt")
	if err != nil || got != filepath.Join(root, "data.txt") {
		t.Fatalf("path=%q err=%v", got, err)
	}
}
