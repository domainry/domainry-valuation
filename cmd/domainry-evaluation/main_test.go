package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecodeFileRejectsUnknownAndTrailingJSON(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "unknown", raw: `{"known":"value","extra":true}`},
		{name: "trailing", raw: `{"known":"value"} {}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "input.json")
			if err := os.WriteFile(path, []byte(test.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			var value struct {
				Known string `json:"known"`
			}
			if err := decodeFile(path, &value); err == nil {
				t.Fatal("invalid JSON document was accepted")
			}
		})
	}
}

func TestWriteJSONUsesExclusivePrivateOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "report.json")
	if err := writeJSON(path, map[string]string{"status": "sealed"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("output mode = %o, want 600", info.Mode().Perm())
	}
	if err = writeJSON(path, map[string]string{"status": "overwritten"}, &bytes.Buffer{}); err == nil {
		t.Fatal("existing output was overwritten")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "sealed") || strings.Contains(string(raw), "overwritten") {
		t.Fatalf("exclusive output changed: %s", raw)
	}
}

func TestRunRejectsUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"unknown"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}
