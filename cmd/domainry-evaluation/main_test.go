package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-evaluation/evaluation"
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

func TestVerifyReportCommandRecomputesPublishedReport(t *testing.T) {
	digest := strings.Repeat("a", 64)
	suite := evaluation.Suite{
		Schema: evaluation.SuiteSchema, Version: evaluation.SuiteContractVersion, ID: "verify-report-v1", Split: evaluation.SplitHoldout, Frozen: true,
		ScorerVersion: evaluation.CurrentScorer, ExecutionSchedule: evaluation.ScheduleCounterbalancedRotation, Surface: evaluation.SurfaceWorkspace,
		Repetitions: 1, Candidate: "candidate", Baseline: "baseline",
		Model:  evaluation.ModelSpec{Provider: "fixture", Protocol: "responses", Model: "fixture", Fingerprint: "fixture-v1", BaseURL: "https://models.example.test/v1", CredentialEnv: "DOMAINRY_MODEL_KEY", ContextTokens: 1_000, OutputTokens: 100},
		Budget: evaluation.Budget{MaxSteps: 2, MaxModelCalls: 2, MaxToolCalls: 2, MaxInputTokens: 1_000, MaxOutputTokens: 100, TimeoutMillis: 1_000},
		Agents: []evaluation.AgentSpec{
			{ID: "baseline", Kind: evaluation.AgentJSONCommand, Executable: "bin/baseline", ArtifactSHA256: digest, ProfileVersion: "baseline-v1", AdapterVersion: "json-v1"},
			{ID: "candidate", Kind: evaluation.AgentJSONCommand, Executable: "bin/candidate", ArtifactSHA256: digest, ProfileVersion: "candidate-v1", AdapterVersion: "json-v1"},
		},
		Cases: []evaluation.CaseSpec{{
			ID: "case-1", Category: "repair", Repository: evaluation.FileEvidence{Path: "fixtures/case-1", SHA256: digest}, Prompt: evaluation.FileEvidence{Path: "prompts/case-1.txt", SHA256: digest},
			Verifier: evaluation.CommandSpec{Argv: []string{"bin/verifier"}, ArtifactSHA256: digest, TimeoutMillis: 1_000}, Requirements: []evaluation.RequirementSpec{{ID: "verified", Description: "verified"}}, AllowedChangePrefixes: []string{"fixed.txt"},
		}},
		Gates: evaluation.Gates{
			RequiredCategories: []string{"repair"}, MinSuccessRate: 1, MinRequirementPassRate: 1,
			JointSuccessEfficiency:   evaluation.EfficiencyLimits{MaxModelOperationRatio: 1, MaxModelCallRatio: 1, MaxModelToolCallRatio: 1, MaxToolCallRatio: 1, MaxInputTokenRatio: 1, MaxTotalTokenRatio: 1, MaxP95HarnessDurationRatio: 1, MaxCostRatio: 1},
			CategoryEfficiency:       evaluation.EfficiencyLimits{MaxModelOperationRatio: 1, MaxModelCallRatio: 1, MaxModelToolCallRatio: 1, MaxToolCallRatio: 1, MaxInputTokenRatio: 1, MaxTotalTokenRatio: 1, MaxP95HarnessDurationRatio: 1, MaxCostRatio: 1},
			RequireSuccessNonregress: true,
		},
	}
	var err error
	suite, err = evaluation.SealSuite(suite)
	if err != nil {
		t.Fatal(err)
	}
	result := func(agent string) evaluation.CaseObservation {
		observation, sealErr := evaluation.SealObservation(evaluation.CaseObservation{
			CaseID: "case-1", Repetition: 1, Category: "repair", AgentID: agent, AgentStatus: evaluation.RunCompleted, Accepted: true, VerifierPassed: true,
			Requirements: []evaluation.RequirementResult{{ID: "verified", Passed: true, Evidence: []string{"fixture"}}}, AttemptDurationMillis: 1, TaskDurationMillis: 1, LatencyAttribution: evaluation.LatencyEndToEndOnly, ModelMode: evaluation.ModelModeLive,
		})
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		return observation
	}
	suiteSHA256, _ := evaluation.SuiteSHA256(suite)
	observations := evaluation.ObservationSuite{Schema: evaluation.ObservationSchema, Version: evaluation.ObservationContractVersion, Suite: suite, SuiteSHA256: suiteSHA256, Results: []evaluation.CaseObservation{result("baseline"), result("candidate")}}
	report, err := evaluation.Evaluate(observations)
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	observationsPath, reportPath := filepath.Join(directory, "observations.json"), filepath.Join(directory, "report.json")
	if err = writeJSON(observationsPath, observations, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err = writeJSON(reportPath, report, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := verifyReportCommand([]string{"-observations", observationsPath, "-report", reportPath}, &stdout, &stderr); code != 0 || strings.TrimSpace(stdout.String()) != report.EvidenceSHA256 {
		t.Fatalf("verify-report failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
