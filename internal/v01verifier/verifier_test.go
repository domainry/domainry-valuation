package v01verifier

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/domainry/domainry-evaluation/evaluation"
)

func TestCorporaStartGreenPublicAndRedHidden(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate verifier source")
	}
	benchmarkRoot := filepath.Clean(filepath.Join(filepath.Dir(source), "..", "..", "benchmarks"))
	if len(cases) != 14 {
		t.Fatalf("case definitions=%d want 14", len(cases))
	}
	for caseID := range cases {
		t.Run(caseID, func(t *testing.T) {
			split := "v01-development"
			if strings.HasPrefix(caseID, "holdout-") {
				split = "v01-holdout"
			}
			workspace := filepath.Join(t.TempDir(), "workspace")
			if err := evaluation.CopyTree(filepath.Join(benchmarkRoot, split, "cases", caseID), workspace); err != nil {
				t.Fatal(err)
			}
			passed, requirements := Verify(t.Context(), caseID, workspace)
			if passed || len(requirements) != 2 || requirements[0].Passed {
				t.Fatalf("unrepaired fixture unexpectedly passed: %+v", requirements)
			}
		})
	}
}
