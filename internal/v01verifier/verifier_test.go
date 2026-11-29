package v01verifier

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/domainry/domainry-evaluation/evaluation"
)

func TestDevelopmentCorpusStartsGreenPublicAndRedHidden(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate verifier source")
	}
	corpus := filepath.Clean(filepath.Join(filepath.Dir(source), "..", "..", "benchmarks", "v01-development", "cases"))
	if len(cases) != 7 {
		t.Fatalf("case definitions=%d want 7", len(cases))
	}
	for caseID := range cases {
		t.Run(caseID, func(t *testing.T) {
			workspace := filepath.Join(t.TempDir(), "workspace")
			if err := evaluation.CopyTree(filepath.Join(corpus, caseID), workspace); err != nil {
				t.Fatal(err)
			}
			passed, requirements := Verify(t.Context(), caseID, workspace)
			if passed || len(requirements) != 2 || requirements[0].Passed {
				t.Fatalf("unrepaired fixture unexpectedly passed: %+v", requirements)
			}
		})
	}
}
