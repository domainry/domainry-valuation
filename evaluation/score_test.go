package evaluation

import (
	"strings"
	"testing"
)

func fixtureSuite(t *testing.T) Suite {
	t.Helper()
	suite := Suite{
		Schema: SuiteSchema, Version: ContractVersion, ID: "coding-core-v1", Split: SplitHoldout, Frozen: true,
		ScorerVersion: CurrentScorer, Candidate: "domainry", Baseline: "control",
		Model:   ModelSpec{Provider: "gateway", Protocol: "responses", Model: "frontier", Fingerprint: "frontier-v1", Reasoning: "high", BaseURL: "https://models.example.test", CredentialEnv: "DOMAINRY_AGENT_MODEL_API_KEY", ContextTokens: 200_000, OutputTokens: 32_000},
		Budget:  Budget{MaxSteps: 8, MaxToolCalls: 8, MaxInputTokens: 10_000, MaxOutputTokens: 2_000, TimeoutMillis: 60_000, MaxCostMicros: 10_000},
		Pricing: Pricing{InputMicrosPerMillion: 2_000_000, OutputMicrosPerMillion: 8_000_000},
		Agents: []AgentSpec{
			{ID: "control", Kind: AgentJSONCommand, Executable: "bin/control", ArtifactSHA256: strings.Repeat("1", 64), ProfileVersion: "control-v1", AdapterVersion: "json-v1"},
			{ID: "domainry", Kind: AgentDomainry, Executable: "bin/domainry-agent-headless", ArtifactSHA256: strings.Repeat("2", 64), ProfileVersion: "domainry-coding-v2", AdapterVersion: "headless-v1"},
		},
		Cases: []CaseSpec{{
			ID: "case-1", Category: "repair", Repository: FileEvidence{Path: "fixtures/case-1", SHA256: strings.Repeat("3", 64)}, Prompt: FileEvidence{Path: "prompts/case-1.txt", SHA256: strings.Repeat("4", 64)},
			Verifier: CommandSpec{Argv: []string{"bin/verifier", "./..."}, ArtifactSHA256: strings.Repeat("5", 64), TimeoutMillis: 30_000}, Requirements: []RequirementSpec{{ID: "tests", Description: "focused tests pass"}, {ID: "scope", Description: "unrelated files remain unchanged"}},
		}},
		Gates: Gates{RequiredCategories: []string{"repair"}, MinSuccessRate: 1, MinRequirementPassRate: 1, MinFailureRecoveryRate: 0.95, MaxInputTokenRatio: 1, MaxP95DurationRatio: 1.25, MaxCostRatio: 1, RequireSuccessNonregress: true},
	}
	sealed, err := SealSuite(suite)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func observation(t *testing.T, agent string, status string, verifier bool, input int64, duration int64) CaseObservation {
	t.Helper()
	result := CaseObservation{
		CaseID: "case-1", Category: "repair", AgentID: agent, AgentStatus: status, Accepted: status == RunCompleted, VerifierPassed: verifier,
		Requirements:     []RequirementResult{{ID: "tests", Passed: verifier, Evidence: []string{"verifier:exit-0"}}, {ID: "scope", Passed: verifier, Evidence: []string{"tree:allowed"}}},
		InjectedFailures: 1, RecoveredFailures: map[bool]int{true: 1, false: 0}[verifier], DurationMillis: duration,
		Usage: Usage{ModelCalls: 2, ToolCalls: 2, InputTokens: input, OutputTokens: 100, CostMicros: tokenCost(input, 100, Pricing{InputMicrosPerMillion: 2_000_000, OutputMicrosPerMillion: 8_000_000})},
	}
	if !verifier {
		for index := range result.Requirements {
			result.Requirements[index].Evidence = nil
			result.Requirements[index].Explanation = "verifier failed"
		}
	}
	sealed, err := SealObservation(result)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestEvaluateUsesEveryCaseAndAppliesMechanicalGates(t *testing.T) {
	suite := fixtureSuite(t)
	suiteHash, _ := SuiteSHA256(suite)
	report, err := Evaluate(ObservationSuite{
		Schema: ObservationSchema, Version: ContractVersion, Suite: suite, SuiteSHA256: suiteHash,
		Results: []CaseObservation{observation(t, "control", RunFailed, false, 1_000, 2_000), observation(t, "domainry", RunCompleted, true, 900, 1_500)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Passed || len(report.Arms) != 2 || report.Arms[1].Successes != 1 || report.Arms[0].Successes != 0 || report.Comparison.InputTokenRatio == nil || *report.Comparison.InputTokenRatio != 0.9 {
		t.Fatalf("unexpected report: %+v", report)
	}
}

func TestEvaluateRejectsMissingTamperedAndOverBudgetEvidence(t *testing.T) {
	suite := fixtureSuite(t)
	suiteHash, _ := SuiteSHA256(suite)
	valid := observation(t, "domainry", RunCompleted, true, 900, 1_500)
	tests := []struct {
		name    string
		results []CaseObservation
	}{
		{"missing arm", []CaseObservation{valid}},
		{"tampered evidence", []CaseObservation{observation(t, "control", RunFailed, false, 1_000, 2_000), func() CaseObservation { changed := valid; changed.VerifierPassed = false; return changed }()}},
		{"over budget", []CaseObservation{observation(t, "control", RunFailed, false, 1_000, 2_000), func() CaseObservation {
			changed := valid
			changed.Usage.ToolCalls = 99
			changed, _ = SealObservation(changed)
			return changed
		}()}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: test.results}); err == nil {
				t.Fatal("invalid observations were accepted")
			}
		})
	}
}

func TestValidateSuiteRejectsHoldoutDriftAndCredentialArguments(t *testing.T) {
	suite := fixtureSuite(t)
	drifted := suite
	drifted.Cases[0].Prompt.SHA256 = strings.Repeat("5", 64)
	if err := ValidateSuite(drifted); err == nil || !strings.Contains(err.Error(), "dataset hash") {
		t.Fatalf("holdout drift was accepted: %v", err)
	}
	leaked := suite
	leaked.Agents = append([]AgentSpec(nil), suite.Agents...)
	leaked.Agents[0].PublicArguments = []string{"--api-key=sentinel"}
	leaked, _ = SealSuite(leaked)
	if err := ValidateSuite(leaked); err == nil || !strings.Contains(err.Error(), "credential") {
		t.Fatalf("credential argument was accepted: %v", err)
	}
}
