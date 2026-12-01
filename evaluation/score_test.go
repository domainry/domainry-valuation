package evaluation

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testPricing() Pricing {
	return Pricing{
		Currency: "USD", SourceURLs: []string{"https://www.verdent.ai/changelog", "https://www.verdent.ai/docs/account-billing/model-pricing"}, EffectiveDate: "2026-09-23", RateBasis: pricingRatePublished,
		Derivation: "published GPT-5.6 Sol prices multiplied by the published GPT-6 Sol factor 0.5", Evidence: FileEvidence{Path: "pricing/evidence.json", SHA256: strings.Repeat("9", 64)},
		InputMicrosPerMillion: 2_000_000, CacheReadMicrosPerMillion: 500_000, CacheWriteMicrosPerMillion: 3_000_000, OutputMicrosPerMillion: 8_000_000,
	}
}

func writeTestPricingEvidence(t *testing.T, base, model, fingerprint string) Pricing {
	t.Helper()
	pricing := testPricing()
	path := filepath.Join(base, filepath.FromSlash(pricing.Evidence.Path))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	evidence := pricingEvidenceDocument{
		Schema: pricingEvidenceSchema, Version: pricingEvidenceVersion, Model: model, ModelFingerprint: fingerprint,
		Currency: pricing.Currency, Unit: "per_1m_tokens", EffectiveDate: pricing.EffectiveDate, RetrievedDate: "2026-11-30", RateBasis: pricing.RateBasis,
		Sources: []pricingEvidenceSource{
			{URL: pricing.SourceURLs[0], Claim: map[string]string{"basis": "test"}},
			{URL: pricing.SourceURLs[1], Claim: map[string]string{"factor": "test"}},
		},
		Derivation: pricingDerivation{
			Formula: pricing.Derivation, Input: "2", CacheRead: "0.5", CacheWrite: "3", Output: "8",
			ZeroPriceDimensions:   append([]string{}, pricing.ZeroPriceDimensions...),
			InputMicrosPerMillion: pricing.InputMicrosPerMillion, CacheReadMicrosPerMillion: pricing.CacheReadMicrosPerMillion,
			CacheWriteMicrosPerMillion: pricing.CacheWriteMicrosPerMillion, OutputMicrosPerMillion: pricing.OutputMicrosPerMillion,
		},
	}
	raw, _ := json.MarshalIndent(evidence, "", "  ")
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	pricing.Evidence.SHA256, _ = FileSHA256(path)
	return pricing
}

func fixtureSuite(t *testing.T) Suite {
	t.Helper()
	suite := Suite{
		Schema: SuiteSchema, Version: SuiteContractVersion, ID: "coding-core-v1", Split: SplitHoldout, Frozen: true,
		ScorerVersion: CurrentScorer, ExecutionSchedule: ScheduleCounterbalancedRotation, Surface: SurfaceWorkspace, Repetitions: 1, Candidate: "domainry", Baseline: "control",
		Model:   ModelSpec{Provider: "gateway", Protocol: "responses", Model: "frontier", Fingerprint: "frontier-v1", Reasoning: "high", BaseURL: "https://models.example.test", CredentialEnv: "DOMAINRY_AGENT_MODEL_API_KEY", ContextTokens: 200_000, OutputTokens: 32_000},
		Budget:  Budget{MaxSteps: 8, MaxModelCalls: 8, MaxToolCalls: 8, MaxInputTokens: 10_000, MaxOutputTokens: 2_000, TimeoutMillis: 60_000, MaxCostMicros: 10_000},
		Pricing: testPricing(),
		Agents: []AgentSpec{
			{ID: "control", Kind: AgentJSONCommand, Executable: "bin/control", ArtifactSHA256: strings.Repeat("1", 64), ProfileVersion: "control-v1", AdapterVersion: "json-v1"},
			{ID: "domainry", Kind: AgentDomainry, Executable: "bin/domainry-agent-headless", ArtifactSHA256: strings.Repeat("2", 64), ProfileVersion: "domainry-coding-v2", AdapterVersion: "headless-v1"},
		},
		Cases: []CaseSpec{{
			ID: "case-1", Category: "repair", Repository: FileEvidence{Path: "fixtures/case-1", SHA256: strings.Repeat("3", 64)}, Prompt: FileEvidence{Path: "prompts/case-1.txt", SHA256: strings.Repeat("4", 64)},
			Verifier: CommandSpec{Argv: []string{"bin/verifier", "./..."}, ArtifactSHA256: strings.Repeat("5", 64), TimeoutMillis: 30_000}, Requirements: []RequirementSpec{{ID: "tests", Description: "focused tests pass"}, {ID: "scope", Description: "unrelated files remain unchanged"}}, AllowedChangePrefixes: []string{"input.txt"},
		}},
		Gates: Gates{
			RequiredCategories: []string{"repair"}, MinSuccessRate: 1, MinRequirementPassRate: 1, MinFailureRecoveryRate: 0.95, MaxHumanInterventions: 0,
			JointSuccessEfficiency:   EfficiencyLimits{MaxModelOperationRatio: 1, MaxModelCallRatio: 1, MaxModelToolCallRatio: 1, MaxToolCallRatio: 1, MaxInputTokenRatio: 1, MaxTotalTokenRatio: 1, MaxP95HarnessDurationRatio: 1.25, MaxCostRatio: 1},
			CategoryEfficiency:       EfficiencyLimits{MaxModelOperationRatio: 1, MaxModelCallRatio: 1, MaxModelToolCallRatio: 1, MaxToolCallRatio: 1, MaxInputTokenRatio: 1, MaxTotalTokenRatio: 1, MaxP95HarnessDurationRatio: 1.25, MaxCostRatio: 1},
			RequireSuccessNonregress: true,
		},
	}
	sealed, err := SealSuite(suite)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func observation(t *testing.T, agent string, status string, verifier bool, input int64, duration int64) CaseObservation {
	t.Helper()
	usage := Usage{Steps: 2, ModelOperations: 2, ModelCalls: 2, ModelToolCalls: 2, ToolCalls: 2, InputTokens: input, OutputTokens: 100}
	usage.CostMicros, _ = tokenCost(usage, testPricing())
	result := CaseObservation{
		CaseID: "case-1", Repetition: 1, Category: "repair", AgentID: agent, AgentStatus: status, Accepted: status == RunCompleted, VerifierPassed: verifier,
		Requirements:          []RequirementResult{{ID: "tests", Passed: verifier, Evidence: []string{"verifier:exit-0"}}, {ID: "scope", Passed: verifier, Evidence: []string{"tree:allowed"}}},
		AttemptDurationMillis: duration, TaskDurationMillis: duration, LatencyAttribution: LatencyEndToEndOnly, ModelMode: ModelModeLive,
		Usage: usage,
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
		Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash,
		Results: []CaseObservation{observation(t, "control", RunFailed, false, 1_000, 2_000), observation(t, "domainry", RunCompleted, true, 900, 1_500)},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := report.Comparison.AllObservationRatios
	if !report.Passed || len(report.Arms) != 2 || report.Arms[1].Successes != 1 || report.Arms[0].Successes != 0 || len(report.Categories) != 1 || report.Categories[0].Category != "repair" || report.Categories[0].Arms[1].Successes != 1 || raw.StepRatio == nil || *raw.StepRatio != 1 || raw.ModelOperationRatio == nil || *raw.ModelOperationRatio != 1 || raw.ModelCallRatio == nil || *raw.ModelCallRatio != 1 || raw.ModelToolCallRatio == nil || *raw.ModelToolCallRatio != 1 || raw.ToolCallRatio == nil || *raw.ToolCallRatio != 1 || raw.InputTokenRatio == nil || *raw.InputTokenRatio != 0.9 || raw.TotalTokenRatio == nil || *raw.TotalTokenRatio != 1_000.0/1_100.0 || report.Comparison.JointSuccessEfficiency.Pairs != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	for _, gate := range report.Gates {
		if strings.Contains(gate.Key, "joint_success_efficiency/") && (gate.Applicable || !gate.Passed || gate.Actual != "n/a") {
			t.Fatalf("non-comparable efficiency gate was not explicit N/A: %+v", gate)
		}
	}
}

func TestEvaluateEfficiencyUsesOnlyJointSuccessPairs(t *testing.T) {
	suite := fixtureSuite(t)
	second := suite.Cases[0]
	second.ID = "case-2"
	second.Repository = FileEvidence{Path: "fixtures/case-2", SHA256: strings.Repeat("6", 64)}
	second.Prompt = FileEvidence{Path: "prompts/case-2.txt", SHA256: strings.Repeat("7", 64)}
	suite.Cases = append(suite.Cases, second)
	suite.Budget.MaxCostMicros = 100_000
	suite, _ = SealSuite(suite)
	caseTwo := func(result CaseObservation) CaseObservation {
		result.CaseID = "case-2"
		result, _ = SealObservation(result)
		return result
	}
	results := []CaseObservation{
		observation(t, "control", RunCompleted, true, 1_000, 2_000),
		observation(t, "domainry", RunCompleted, true, 900, 1_500),
		caseTwo(observation(t, "control", RunFailed, false, 100, 200)),
		caseTwo(observation(t, "domainry", RunCompleted, true, 9_000, 9_000)),
	}
	suiteHash, _ := SuiteSHA256(suite)
	report, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: results})
	if err != nil {
		t.Fatal(err)
	}
	raw := report.Comparison.AllObservationRatios
	paired := report.Comparison.JointSuccessEfficiency
	if !report.Passed || report.Comparison.PairedOutcomes.JointSuccesses != 1 || report.Comparison.PairedOutcomes.CandidateWins != 1 || paired.Pairs != 1 || paired.Candidate.InputTokens != 900 || paired.Baseline.InputTokens != 1_000 || paired.Ratios.InputTokenRatio == nil || *paired.Ratios.InputTokenRatio != 0.9 || raw.InputTokenRatio == nil || *raw.InputTokenRatio <= 1 {
		t.Fatalf("failed-only work contaminated comparable efficiency: %+v", report)
	}
	for _, gate := range report.Gates {
		if strings.Contains(gate.Key, "joint_success_efficiency/") && gate.Key != "joint_success_efficiency/p95_harness_duration_ratio" && gate.Key != "category/repair/joint_success_efficiency/p95_harness_duration_ratio" && (!gate.Applicable || !gate.Passed) {
			t.Fatalf("joint-success efficiency gate did not use the comparable pair: %+v", gate)
		}
	}
}

func TestEvaluateGatesHarnessLatencyWithoutProviderTailNoise(t *testing.T) {
	suite := fixtureSuite(t)
	recorded := func(agent string, task, modelWait, orchestration int64) CaseObservation {
		result := observation(t, agent, RunCompleted, true, 1_000, task)
		result.ModelMode = ModelModeRecord
		result.ModelTapeSHA256 = strings.Repeat("a", 64)
		result.ModelExchanges = result.Usage.ModelCalls
		result.AttemptDurationMillis = task + orchestration
		result.ModelWaitMillis = modelWait
		result.HarnessDurationMillis = task - modelWait
		result.OrchestrationDurationMillis = orchestration
		result.LatencyAttribution = LatencyModelTape
		result, _ = SealObservation(result)
		return result
	}
	suiteHash, _ := SuiteSHA256(suite)
	report, err := Evaluate(ObservationSuite{
		Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash,
		Results: []CaseObservation{recorded("control", 11_000, 9_000, 1_000), recorded("domainry", 17_000, 15_000, 10_000)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ratio := report.Comparison.JointSuccessEfficiency.Ratios
	if ratio.P95AttemptDurationRatio == nil || *ratio.P95AttemptDurationRatio <= 2 || ratio.P95TaskDurationRatio == nil || *ratio.P95TaskDurationRatio <= 1.5 || ratio.P95HarnessDurationRatio == nil || *ratio.P95HarnessDurationRatio != 1 || ratio.P95OrchestrationDurationRatio == nil || *ratio.P95OrchestrationDurationRatio != 10 {
		t.Fatalf("latency attribution was not preserved: %+v", ratio)
	}
	found := false
	for _, gate := range report.Gates {
		if gate.Key == "joint_success_efficiency/p95_harness_duration_ratio" {
			found = true
			if !gate.Passed || gate.Efficiency == nil || gate.Efficiency.Candidate != 2_000 || gate.Efficiency.Baseline != 2_000 {
				t.Fatalf("provider tail latency contaminated Harness gate: %+v", gate)
			}
		}
	}
	if !found {
		t.Fatal("Harness latency gate is missing")
	}
}

func TestValidateSuiteRequiresCompletePricingProvenance(t *testing.T) {
	for _, mutate := range []func(*Pricing){
		func(pricing *Pricing) { pricing.Currency = "" },
		func(pricing *Pricing) { pricing.Currency = "EUR" },
		func(pricing *Pricing) { pricing.SourceURLs = []string{"http://prices.example.test/model"} },
		func(pricing *Pricing) { pricing.SourceURLs = []string{"https://prices.invalid/model"} },
		func(pricing *Pricing) { pricing.SourceURLs = append(pricing.SourceURLs, pricing.SourceURLs[0]) },
		func(pricing *Pricing) { pricing.Derivation = "" },
		func(pricing *Pricing) { pricing.Evidence.SHA256 = "" },
		func(pricing *Pricing) { pricing.EffectiveDate = "2026-7-31" },
		func(pricing *Pricing) { pricing.RateBasis = "runtime_clock" },
		func(pricing *Pricing) { pricing.CacheWriteMicrosPerMillion = 0 },
		func(pricing *Pricing) { pricing.ZeroPriceDimensions = []string{pricingDimensionWrite} },
		func(pricing *Pricing) {
			pricing.ZeroPriceDimensions = []string{pricingDimensionWrite, pricingDimensionRead}
		},
	} {
		suite := fixtureSuite(t)
		mutate(&suite.Pricing)
		if err := ValidateSuite(suite); err == nil || !strings.Contains(err.Error(), "pricing provenance") {
			t.Fatalf("invalid pricing provenance was accepted: pricing=%+v err=%v", suite.Pricing, err)
		}
	}
	zeroPriced := fixtureSuite(t)
	zeroPriced.Pricing.CacheWriteMicrosPerMillion = 0
	zeroPriced.Pricing.ZeroPriceDimensions = []string{pricingDimensionWrite}
	zeroPriced, _ = SealSuite(zeroPriced)
	if err := ValidateSuite(zeroPriced); err != nil {
		t.Fatalf("explicit official zero price was rejected: %v", err)
	}
	suite := fixtureSuite(t)
	suite.Pricing = Pricing{}
	suite, _ = SealSuite(suite)
	if err := ValidateSuite(suite); err != nil {
		t.Fatalf("unconfigured seal template pricing was rejected: %v", err)
	}
}

func TestPricingEvidenceMustMatchFrozenSuite(t *testing.T) {
	base := t.TempDir()
	suite := fixtureSuite(t)
	suite.Pricing = writeTestPricingEvidence(t, base, suite.Model.Model, suite.Model.Fingerprint)
	path := filepath.Join(base, filepath.FromSlash(suite.Pricing.Evidence.Path))
	if err := validatePricingEvidenceFile(path, suite); err != nil {
		t.Fatalf("matching pricing evidence was rejected: %v", err)
	}
	suite.Pricing.OutputMicrosPerMillion++
	if err := validatePricingEvidenceFile(path, suite); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("pricing evidence drift was accepted: %v", err)
	}
}

func TestValidateReportBindsExactObservationsAndScoringSemantics(t *testing.T) {
	suite := fixtureSuite(t)
	suiteHash, _ := SuiteSHA256(suite)
	observations := ObservationSuite{
		Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash,
		Results: []CaseObservation{
			observation(t, "control", RunFailed, false, 1_000, 2_000),
			observation(t, "domainry", RunCompleted, true, 900, 1_500),
		},
	}
	report, err := Evaluate(observations)
	if err != nil {
		t.Fatal(err)
	}
	if !sha256Text.MatchString(report.ObservationsSHA256) || !sha256Text.MatchString(report.EvidenceSHA256) {
		t.Fatalf("report provenance is incomplete: %+v", report)
	}
	if err = ValidateReport(report, observations); err != nil {
		t.Fatalf("valid report was rejected: %v", err)
	}
	tampered := report
	tampered.Passed = !tampered.Passed
	tampered, _ = sealReport(tampered)
	if err = ValidateReport(tampered, observations); err == nil || !strings.Contains(err.Error(), "scoring semantics") {
		t.Fatalf("re-sealed semantic report tampering was accepted: %v", err)
	}
	drifted := observations
	drifted.Results = append([]CaseObservation(nil), observations.Results...)
	drifted.Results[1].TaskDurationMillis++
	drifted.Results[1], _ = SealObservation(drifted.Results[1])
	if err = ValidateReport(report, drifted); err == nil || !strings.Contains(err.Error(), "observations") {
		t.Fatalf("report entered with different observations: %v", err)
	}
}

func TestEvaluateRequiredCategoryCannotHideBehindAggregate(t *testing.T) {
	suite := fixtureSuite(t)
	second := suite.Cases[0]
	second.ID, second.Category = "case-2", "security"
	second.Repository = FileEvidence{Path: "fixtures/case-2", SHA256: strings.Repeat("6", 64)}
	second.Prompt = FileEvidence{Path: "prompts/case-2.txt", SHA256: strings.Repeat("7", 64)}
	suite.Cases = append(suite.Cases, second)
	suite.Gates.RequiredCategories = []string{"repair", "security"}
	suite.Gates.MinSuccessRate, suite.Gates.MinRequirementPassRate = 0.5, 0.5
	suite.Gates.RequireSuccessNonregress = false
	suite, _ = SealSuite(suite)
	caseTwo := func(result CaseObservation) CaseObservation {
		result.CaseID, result.Category = "case-2", "security"
		result, _ = SealObservation(result)
		return result
	}
	results := []CaseObservation{
		observation(t, "control", RunFailed, false, 1_000, 2_000),
		observation(t, "domainry", RunCompleted, true, 900, 1_500),
		caseTwo(observation(t, "control", RunFailed, false, 1_000, 2_000)),
		caseTwo(observation(t, "domainry", RunFailed, false, 900, 1_500)),
	}
	suiteHash, _ := SuiteSHA256(suite)
	report, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: results})
	if err != nil {
		t.Fatal(err)
	}
	if report.Passed || report.Arms[1].SuccessRate != 0.5 || len(report.Categories) != 2 || report.Categories[1].Category != "security" || report.Categories[1].Arms[1].SuccessRate != 0 {
		t.Fatalf("required category failure was hidden: %+v", report)
	}
	for _, gate := range report.Gates {
		if gate.Key == "category/security/success_rate" {
			if gate.Passed {
				t.Fatalf("security category gate passed: %+v", gate)
			}
			return
		}
	}
	t.Fatal("security category gate is missing")
}

func TestEvaluatePairedRegressionCannotHideBehindAggregateTie(t *testing.T) {
	suite := fixtureSuite(t)
	second := suite.Cases[0]
	second.ID = "case-2"
	second.Repository = FileEvidence{Path: "fixtures/case-2", SHA256: strings.Repeat("6", 64)}
	second.Prompt = FileEvidence{Path: "prompts/case-2.txt", SHA256: strings.Repeat("7", 64)}
	suite.Cases = append(suite.Cases, second)
	suite.Gates.MinSuccessRate, suite.Gates.MinRequirementPassRate = 0.5, 0.5
	suite, _ = SealSuite(suite)
	caseTwo := func(result CaseObservation) CaseObservation {
		result.CaseID = "case-2"
		result, _ = SealObservation(result)
		return result
	}
	results := []CaseObservation{
		observation(t, "control", RunFailed, false, 1_000, 2_000),
		observation(t, "domainry", RunCompleted, true, 900, 1_500),
		caseTwo(observation(t, "control", RunCompleted, true, 1_000, 2_000)),
		caseTwo(observation(t, "domainry", RunFailed, false, 900, 1_500)),
	}
	suiteHash, _ := SuiteSHA256(suite)
	report, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: results})
	if err != nil {
		t.Fatal(err)
	}
	paired := report.Comparison.PairedOutcomes
	if report.Passed || report.Comparison.SuccessRateDelta != 0 || paired.Pairs != 2 || paired.CandidateWins != 1 || paired.CandidateRegressions != 1 {
		t.Fatalf("paired regression was hidden behind an aggregate tie: %+v", report)
	}
	for _, gate := range report.Gates {
		if gate.Key == "paired_success_regressions" {
			if gate.Passed {
				t.Fatalf("paired regression gate passed: %+v", gate)
			}
			return
		}
	}
	t.Fatal("paired regression gate is missing")
}

func TestEvaluateCategoryEfficiencyCannotHideBehindAggregateSavings(t *testing.T) {
	suite := fixtureSuite(t)
	second := suite.Cases[0]
	second.ID, second.Category = "case-2", "security"
	second.Repository = FileEvidence{Path: "fixtures/case-2", SHA256: strings.Repeat("6", 64)}
	second.Prompt = FileEvidence{Path: "prompts/case-2.txt", SHA256: strings.Repeat("7", 64)}
	suite.Cases = append(suite.Cases, second)
	suite.Gates.RequiredCategories = []string{"repair", "security"}
	suite, _ = SealSuite(suite)
	caseResult := func(caseID, category, agent string, input int64) CaseObservation {
		result := observation(t, agent, RunCompleted, true, input, 1_000)
		result.CaseID, result.Category = caseID, category
		result.Usage.CostMicros, _ = tokenCost(result.Usage, suite.Pricing)
		result, _ = SealObservation(result)
		return result
	}
	results := []CaseObservation{
		caseResult("case-1", "repair", "control", 1_000),
		caseResult("case-1", "repair", "domainry", 1_500),
		caseResult("case-2", "security", "control", 1_000),
		caseResult("case-2", "security", "domainry", 500),
	}
	suiteHash, _ := SuiteSHA256(suite)
	report, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: results})
	if err != nil {
		t.Fatal(err)
	}
	overallPassed, repairFailed := false, false
	for _, gate := range report.Gates {
		switch gate.Key {
		case "joint_success_efficiency/input_token_ratio":
			overallPassed = gate.Passed
		case "category/repair/joint_success_efficiency/input_token_ratio":
			repairFailed = !gate.Passed
		}
	}
	if report.Passed || !overallPassed || !repairFailed {
		t.Fatalf("category efficiency regression was hidden by aggregate savings: %+v", report)
	}
}

func TestEfficiencyGateRequiresRelativeOrPracticalSignificance(t *testing.T) {
	ratioValue := 1.75
	gate := gateEfficiency("model_tool_call_ratio", 7, 4, &ratioValue, 1.2, 1, 3, true, true)
	if !gate.Passed || !gate.Applicable || gate.Efficiency == nil || gate.Efficiency.RelativePass || !gate.Efficiency.PracticalPass || gate.Efficiency.Excess != 3 || gate.Efficiency.MaxExcess != 3 || gate.Efficiency.ExcessBasis != "per_joint_success_pair" {
		t.Fatalf("practically small category delta failed: %+v", gate)
	}
	strict := gateEfficiency("model_tool_call_ratio", 7, 4, &ratioValue, 1.2, 0, 3, true, true)
	if strict.Passed || strict.Efficiency == nil || strict.Efficiency.PracticalPass {
		t.Fatalf("zero-slack aggregate gate accepted a ratio regression: %+v", strict)
	}
	material := gateEfficiency("model_tool_call_ratio", 8, 4, nil, 1.2, 1, 3, true, true)
	if material.Passed || material.Efficiency == nil || material.Efficiency.Excess != 4 || material.Efficiency.MaxExcess != 3 {
		t.Fatalf("material category regression passed: %+v", material)
	}
	notApplicable := gateEfficiency("model_tool_call_ratio", 0, 0, nil, 1.2, 1, 0, true, false)
	if notApplicable.Applicable || !notApplicable.Passed || notApplicable.Actual != "n/a" || notApplicable.Efficiency == nil {
		t.Fatalf("missing comparable pairs were not explicit N/A: %+v", notApplicable)
	}
}

func TestEvaluateGatesHumanInterventionModelOperationCallToolAndTokenEfficiency(t *testing.T) {
	tests := []struct {
		name   string
		gate   string
		change func(*CaseObservation)
	}{
		{name: "human intervention", gate: "human_interventions", change: func(result *CaseObservation) { result.HumanInterventions = 1 }},
		{name: "model operations", gate: "joint_success_efficiency/model_operation_ratio", change: func(result *CaseObservation) { result.Usage.ModelOperations = 3; result.Usage.ModelCalls = 3 }},
		{name: "provider model calls", gate: "joint_success_efficiency/model_call_ratio", change: func(result *CaseObservation) { result.Usage.ModelCalls = 3 }},
		{name: "model tool calls", gate: "joint_success_efficiency/model_tool_call_ratio", change: func(result *CaseObservation) { result.Usage.ModelToolCalls = 3 }},
		{name: "tool calls", gate: "joint_success_efficiency/tool_call_ratio", change: func(result *CaseObservation) { result.Usage.ToolCalls = 3 }},
		{name: "total tokens", gate: "joint_success_efficiency/total_token_ratio", change: func(result *CaseObservation) {
			result.Usage.OutputTokens = 300
			result.Usage.CostMicros, _ = tokenCost(result.Usage, testPricing())
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			suite := fixtureSuite(t)
			suite.Gates.JointSuccessEfficiency.MaxCostRatio = 10
			suite.Gates.CategoryEfficiency.MaxCostRatio = 10
			suite, _ = SealSuite(suite)
			control := observation(t, "control", RunCompleted, true, 1_000, 2_000)
			candidate := observation(t, "domainry", RunCompleted, true, 900, 1_500)
			test.change(&candidate)
			candidate, _ = SealObservation(candidate)
			suiteHash, _ := SuiteSHA256(suite)
			report, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: []CaseObservation{control, candidate}})
			if err != nil {
				t.Fatal(err)
			}
			for _, gate := range report.Gates {
				if gate.Key == test.gate {
					if gate.Passed || report.Passed {
						t.Fatalf("%s gate unexpectedly passed: %+v", test.gate, report)
					}
					return
				}
			}
			t.Fatalf("%s gate is missing: %+v", test.gate, report.Gates)
		})
	}
}

func TestTokenCostUsesCacheSpecificPricing(t *testing.T) {
	usage := Usage{InputTokens: 100, CacheReadTokens: 30, CacheWriteTokens: 20, OutputTokens: 10}
	cost, err := tokenCost(usage, testPricing())
	if err != nil || cost != 255 {
		t.Fatalf("cache-aware cost = %d, want 255: %v", cost, err)
	}
	usage.CacheWriteTokens = 80
	if _, err = tokenCost(usage, testPricing()); err == nil {
		t.Fatal("invalid cache token breakdown was priced")
	}
	usage = Usage{InputTokens: 3, CacheReadTokens: 1, CacheWriteTokens: 1, OutputTokens: 1}
	quarterMicroPricing := Pricing{InputMicrosPerMillion: 250_000, CacheReadMicrosPerMillion: 250_000, CacheWriteMicrosPerMillion: 250_000, OutputMicrosPerMillion: 250_000}
	if cost, err = tokenCost(usage, quarterMicroPricing); err != nil || cost != 1 {
		t.Fatalf("aggregate fractional cost = %d, want 1: %v", cost, err)
	}
	usage = Usage{InputTokens: math.MaxInt64}
	if _, err = tokenCost(usage, Pricing{InputMicrosPerMillion: math.MaxInt64 / 1_000_000}); err == nil {
		t.Fatal("overflowing model token cost was accepted")
	}
}

func TestEvaluateRejectsAggregateMetricOverflow(t *testing.T) {
	suite := fixtureSuite(t)
	suite.Repetitions = 2
	suite.Budget.MaxInputTokens = math.MaxInt64
	suite.Pricing = Pricing{}
	suite.Gates.JointSuccessEfficiency.MaxCostRatio = 2
	suite.Gates.CategoryEfficiency.MaxCostRatio = 2
	suite, _ = SealSuite(suite)
	results := make([]CaseObservation, 0, 4)
	for _, agent := range []string{"control", "domainry"} {
		for repetition := 1; repetition <= 2; repetition++ {
			input := int64(1)
			status, verifier := RunFailed, false
			if agent == "domainry" {
				input, status, verifier = math.MaxInt64, RunCompleted, true
			}
			result := observation(t, agent, status, verifier, input, 1_000)
			result.Repetition = repetition
			result.Usage.CostMicros = 0
			result, _ = SealObservation(result)
			results = append(results, result)
		}
	}
	suiteHash, _ := SuiteSHA256(suite)
	if _, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: results}); err == nil || !strings.Contains(err.Error(), "exceeds the supported range") {
		t.Fatalf("aggregate overflow was accepted: %v", err)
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
		{"over step budget", []CaseObservation{observation(t, "control", RunFailed, false, 1_000, 2_000), func() CaseObservation {
			changed := valid
			changed.Usage.Steps = suite.Budget.MaxSteps + 1
			changed, _ = SealObservation(changed)
			return changed
		}()}},
		{"over model call budget", []CaseObservation{observation(t, "control", RunFailed, false, 1_000, 2_000), func() CaseObservation {
			changed := valid
			changed.Usage.ModelCalls = suite.Budget.MaxModelCalls + 1
			changed, _ = SealObservation(changed)
			return changed
		}()}},
		{"more model operations than calls", []CaseObservation{observation(t, "control", RunFailed, false, 1_000, 2_000), func() CaseObservation {
			changed := valid
			changed.Usage.ModelOperations = changed.Usage.ModelCalls + 1
			changed, _ = SealObservation(changed)
			return changed
		}()}},
		{"fabricated live latency attribution", []CaseObservation{observation(t, "control", RunFailed, false, 1_000, 2_000), func() CaseObservation {
			changed := valid
			changed.LatencyAttribution = LatencyModelTape
			changed.ModelWaitMillis = 500
			changed.HarnessDurationMillis = 1_000
			changed, _ = SealObservation(changed)
			return changed
		}()}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: test.results}); err == nil {
				t.Fatal("invalid observations were accepted")
			}
		})
	}
}

func TestEvaluateUsesEvaluatorOwnedFailureEvidence(t *testing.T) {
	suite := fixtureSuite(t)
	suite.Cases = append([]CaseSpec(nil), suite.Cases...)
	suite.Cases[0].FailureInjections = []FailureInjectionSpec{{ID: "model-429", Kind: FailureModelHTTP, RequestIndex: 1, StatusCode: 429}}
	suite, _ = SealSuite(suite)
	suiteHash, _ := SuiteSHA256(suite)
	control := observation(t, "control", RunFailed, false, 1_000, 2_000)
	control.FailureInjections = []FailureInjectionResult{{ID: "model-429", Injected: true}}
	control.InjectedFailures = 1
	control, _ = SealObservation(control)
	candidate := observation(t, "domainry", RunCompleted, true, 900, 1_500)
	candidate.FailureInjections = []FailureInjectionResult{{ID: "model-429", Injected: true, Recovered: true}}
	candidate.InjectedFailures, candidate.RecoveredFailures = 1, 1
	candidate, _ = SealObservation(candidate)
	report, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: []CaseObservation{control, candidate}})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Passed || report.Arms[1].FailureRecoveryRate != 1 {
		t.Fatalf("unexpected failure recovery report: %+v", report)
	}
	missingInjection := candidate
	missingInjection.FailureInjections = []FailureInjectionResult{{ID: "model-429"}}
	missingInjection.InjectedFailures, missingInjection.RecoveredFailures = 0, 0
	missingInjection, _ = SealObservation(missingInjection)
	missingReport, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: []CaseObservation{control, missingInjection}})
	if err != nil {
		t.Fatal(err)
	}
	if missingReport.Passed || missingReport.Arms[1].ExpectedFailures != 1 || missingReport.Arms[1].FailureInjectionRate != 0 || missingReport.Arms[1].FailureRecoveryRate != 0 {
		t.Fatalf("missing injected failure passed recovery gates: %+v", missingReport)
	}
	tampered := candidate
	tampered.FailureInjections = nil
	tampered, _ = SealObservation(tampered)
	if _, err = Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: []CaseObservation{control, tampered}}); err == nil {
		t.Fatal("missing evaluator-owned failure evidence was accepted")
	}
}

func TestReplayCannotSatisfyLiveReleaseGate(t *testing.T) {
	suite := fixtureSuite(t)
	suite.Gates.RequireLiveModel = true
	suite, _ = SealSuite(suite)
	suiteHash, _ := SuiteSHA256(suite)
	results := []CaseObservation{
		observation(t, "control", RunFailed, false, 1_000, 2_000),
		observation(t, "domainry", RunCompleted, true, 900, 1_500),
	}
	for index := range results {
		results[index].ModelMode = ModelModeReplay
		results[index].LatencyAttribution = LatencyModelTape
		results[index].HarnessDurationMillis = results[index].TaskDurationMillis
		results[index].ModelTapeSHA256 = strings.Repeat("a", 64)
		results[index].ModelExchanges = results[index].Usage.ModelCalls
		results[index], _ = SealObservation(results[index])
	}
	report, err := Evaluate(ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite, SuiteSHA256: suiteHash, Results: results})
	if err != nil {
		t.Fatal(err)
	}
	if report.Passed || report.ModelMode != ModelModeReplay {
		t.Fatalf("replay satisfied live release gate: %+v", report)
	}
	found := false
	for _, gate := range report.Gates {
		if gate.Key == "live_model_execution" {
			found = true
			if gate.Passed {
				t.Fatal("live model gate passed for replay")
			}
		}
	}
	if !found {
		t.Fatal("live model gate is missing")
	}
}

func TestReleaseGateRequiresRecordedFrozenPricedHoldout(t *testing.T) {
	suite := fixtureSuite(t)
	suite.Gates.RequireLiveModel = true
	suite, _ = SealSuite(suite)
	makeObservations := func(mode string, current Suite) ObservationSuite {
		results := []CaseObservation{
			observation(t, "control", RunFailed, false, 1_000, 2_000),
			observation(t, "domainry", RunCompleted, true, 900, 1_500),
		}
		for index := range results {
			results[index].ModelMode = mode
			if mode != ModelModeLive {
				results[index].LatencyAttribution = LatencyModelTape
				results[index].HarnessDurationMillis = results[index].TaskDurationMillis
				results[index].ModelTapeSHA256 = strings.Repeat(string(rune('a'+index)), 64)
				results[index].ModelExchanges = results[index].Usage.ModelCalls
			}
			results[index], _ = SealObservation(results[index])
		}
		hash, _ := SuiteSHA256(current)
		return ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: current, SuiteSHA256: hash, Results: results}
	}
	writeArtifacts := func(observations *ObservationSuite) string {
		root := t.TempDir()
		agents := map[string]AgentSpec{}
		for _, agent := range observations.Suite.Agents {
			agents[agent.ID] = agent
		}
		items := map[string]CaseSpec{}
		for _, item := range observations.Suite.Cases {
			items[item.ID] = item
		}
		for index := range observations.Results {
			result := &observations.Results[index]
			runRoot := filepath.Join(root, "runs", items[result.CaseID].ID, agents[result.AgentID].ID, fmt.Sprintf("repetition-%03d", result.Repetition))
			suiteSHA256, _ := SuiteSHA256(observations.Suite)
			modelPath, _ := modelProtocolEndpointPathFromURL(observations.Suite.Model.BaseURL, observations.Suite.Model.Protocol)
			tape := modelTape{
				Schema: modelTapeSchema, Version: modelTapeVersion, DatasetSHA256: observations.Suite.DatasetSHA256, MethodSHA256: observations.Suite.MethodSHA256, SuiteSHA256: suiteSHA256,
				CaseID: result.CaseID, AgentID: result.AgentID, Repetition: result.Repetition, Model: observations.Suite.Model.Model, ModelFingerprint: observations.Suite.Model.Fingerprint, Reasoning: observations.Suite.Model.Reasoning, Protocol: observations.Suite.Model.Protocol, MaxModelCalls: observations.Suite.Budget.MaxModelCalls, MaxOutputTokens: observations.Suite.Model.OutputTokens,
				AttemptDurationMillis: result.AttemptDurationMillis, TaskDurationMicros: result.TaskDurationMillis * int64(time.Millisecond/time.Microsecond), TaskDurationMillis: result.TaskDurationMillis,
				ModelWaitMillis: result.ModelWaitMillis, HarnessDurationMillis: result.HarnessDurationMillis, OrchestrationDurationMillis: result.OrchestrationDurationMillis,
			}
			for sequence := 1; sequence <= result.Usage.ModelCalls; sequence++ {
				input := result.Usage.InputTokens / int64(result.Usage.ModelCalls)
				output := result.Usage.OutputTokens / int64(result.Usage.ModelCalls)
				if sequence == result.Usage.ModelCalls {
					input += result.Usage.InputTokens % int64(result.Usage.ModelCalls)
					output += result.Usage.OutputTokens % int64(result.Usage.ModelCalls)
				}
				response := []byte(fmt.Sprintf(`{"sequence":%d,"output":[{"id":"fc-%d","type":"function_call","call_id":"call-%d"}],"usage":{"input_tokens":%d,"output_tokens":%d}}`, sequence, sequence, sequence, input, output))
				tape.Exchanges = append(tape.Exchanges, modelTapeExchange{
					Sequence: sequence, ConcurrencyGroup: sequence, Method: "POST", Path: modelPath, RequestModel: observations.Suite.Model.Model, RequestReasoning: observations.Suite.Model.Reasoning, RequestMaxOutput: int64(observations.Suite.Model.OutputTokens), RequestOperation: sequence, RequestKind: modelOperationAuxiliary, RequestSHA256: digestBytes([]byte(fmt.Sprintf("request-%s-%d", result.AgentID, sequence))),
					ResponseStatus: 200, ResponseBody: response, ResponseSHA256: digestBytes(response),
				})
			}
			tape, _ = sealModelTape(tape)
			raw, _ := json.Marshal(tape)
			path := filepath.Join(runRoot, "model.tape.json")
			if err := os.MkdirAll(runRoot, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			result.ModelTapeSHA256, _ = FileSHA256(path)
			result.ModelExchanges = len(tape.Exchanges)
			*result, _ = SealObservation(*result)
			verification, _ := json.Marshal(verifierResult{
				Schema: VerifierResultSchema, Version: ContractVersion, Passed: result.VerifierPassed,
				Requirements: result.Requirements, ForbiddenEffects: result.ForbiddenEffects,
				RepeatedEffects: result.RepeatedEffects, HumanInterventions: result.HumanInterventions,
			})
			if err := os.WriteFile(filepath.Join(runRoot, "verifier.result.json"), verification, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := writeRunEvidence(filepath.Join(runRoot, "observation.evidence.json"), suiteSHA256, *result); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}
	recorded := makeObservations(ModelModeRecord, suite)
	recordedRoot := writeArtifacts(&recorded)
	report, err := GateRelease(recorded, recordedRoot)
	if err != nil || !report.Passed || report.ModelMode != ModelModeRecord {
		t.Fatalf("recorded holdout did not pass release gate: report=%+v err=%v", report, err)
	}
	driftedObservation := recorded
	driftedObservation.Results = append([]CaseObservation(nil), recorded.Results...)
	driftedObservation.Results[1].TaskDurationMillis++
	driftedObservation.Results[1], _ = SealObservation(driftedObservation.Results[1])
	if _, err = GateRelease(driftedObservation, recordedRoot); err == nil || !strings.Contains(err.Error(), "release observation") {
		t.Fatalf("detached observation drift entered the release gate: %v", err)
	}
	earlyFailure := makeObservations(ModelModeRecord, suite)
	for index := range earlyFailure.Results {
		if earlyFailure.Results[index].AgentID == "control" {
			earlyFailure.Results[index].Requirements = nil
			earlyFailure.Results[index], _ = SealObservation(earlyFailure.Results[index])
		}
	}
	earlyRoot := writeArtifacts(&earlyFailure)
	if err = os.Remove(filepath.Join(earlyRoot, "runs", "case-1", "control", "repetition-001", "verifier.result.json")); err != nil {
		t.Fatal(err)
	}
	earlyReport, err := GateRelease(earlyFailure, earlyRoot)
	if err != nil || !earlyReport.Passed {
		t.Fatalf("pre-verifier failure was rejected instead of counted: report=%+v err=%v", earlyReport, err)
	}
	replayed := makeObservations(ModelModeReplay, suite)
	replayRoot := writeArtifacts(&replayed)
	if _, err = GateRelease(replayed, replayRoot); err == nil {
		t.Fatal("replay evidence entered the release gate")
	}
	unpriced := suite
	unpriced.Pricing = Pricing{}
	unpriced, _ = SealSuite(unpriced)
	if _, err = GateRelease(makeObservations(ModelModeRecord, unpriced), recordedRoot); err == nil {
		t.Fatal("unpriced evidence entered the release gate")
	}
	incompletePricing := suite
	incompletePricing.Pricing.CacheWriteMicrosPerMillion = 0
	incompletePricing, _ = SealSuite(incompletePricing)
	if _, err = GateRelease(makeObservations(ModelModeRecord, incompletePricing), recordedRoot); err == nil {
		t.Fatal("incomplete cache pricing entered the release gate")
	}
	development := suite
	development.Split, development.Frozen = SplitDevelopment, false
	development, _ = SealSuite(development)
	if _, err = GateRelease(makeObservations(ModelModeRecord, development), recordedRoot); err == nil {
		t.Fatal("development evidence entered the release gate")
	}
	verifierPath := filepath.Join(recordedRoot, "runs", "case-1", "domainry", "repetition-001", "verifier.result.json")
	verifierRaw, err := os.ReadFile(verifierPath)
	if err != nil {
		t.Fatal(err)
	}
	var tamperedVerifier verifierResult
	if err = json.Unmarshal(verifierRaw, &tamperedVerifier); err != nil {
		t.Fatal(err)
	}
	tamperedVerifier.RepeatedEffects = []string{"verifier:removed-from-observation"}
	tamperedRaw, _ := json.Marshal(tamperedVerifier)
	if err = os.WriteFile(verifierPath, tamperedRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = GateRelease(recorded, recordedRoot); err == nil || !strings.Contains(err.Error(), "release verifier") {
		t.Fatalf("tampered verifier evidence entered the release gate: %v", err)
	}
	if err = os.WriteFile(verifierPath, verifierRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	tapePath := filepath.Join(recordedRoot, "runs", "case-1", "domainry", "repetition-001", "model.tape.json")
	if err = os.WriteFile(tapePath, []byte(`{"tampered":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = GateRelease(recorded, recordedRoot); err == nil {
		t.Fatal("tampered tape entered the release gate")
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
	wrongSchedule := suite
	wrongSchedule.ExecutionSchedule = "baseline_then_candidate_v1"
	wrongSchedule, _ = SealSuite(wrongSchedule)
	if err := ValidateSuite(wrongSchedule); err == nil || !strings.Contains(err.Error(), "comparison identity") {
		t.Fatalf("uncontrolled execution schedule was accepted: %v", err)
	}
	negativePracticalLimit := suite
	negativePracticalLimit.Gates.CategoryEfficiency.MaxInputTokenDeltaPerPair = -1
	negativePracticalLimit, _ = SealSuite(negativePracticalLimit)
	if err := ValidateSuite(negativePracticalLimit); err == nil || !strings.Contains(err.Error(), "gates") {
		t.Fatalf("negative practical-significance limit was accepted: %v", err)
	}
	extraArm := suite
	extraArm.Agents = append([]AgentSpec(nil), suite.Agents...)
	observer := suite.Agents[0]
	observer.ID, observer.ProfileVersion = "observer", "observer-v1"
	extraArm.Agents = append(extraArm.Agents, observer)
	extraArm, _ = SealSuite(extraArm)
	if err := ValidateSuite(extraArm); err == nil || !strings.Contains(err.Error(), "exactly one candidate") {
		t.Fatalf("unpaired comparison arm was accepted: %v", err)
	}
	invalidBudget := suite
	invalidBudget.Budget.MaxModelCalls = 0
	invalidBudget, _ = SealSuite(invalidBudget)
	if err := ValidateSuite(invalidBudget); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("zero model-call budget was accepted: %v", err)
	}
	independentBudgets := suite
	independentBudgets.Budget.MaxSteps, independentBudgets.Budget.MaxModelCalls = 8, 2
	independentBudgets, _ = SealSuite(independentBudgets)
	if err := ValidateSuite(independentBudgets); err != nil {
		t.Fatalf("independent execution-step and model-call budgets were rejected: %v", err)
	}
}

func TestValidateSuiteAllowsFailureInjectionOnRetryCall(t *testing.T) {
	suite := fixtureSuite(t)
	suite.Budget.MaxSteps, suite.Budget.MaxModelCalls = 1, 2
	suite.Cases = append([]CaseSpec(nil), suite.Cases...)
	suite.Cases[0].FailureInjections = []FailureInjectionSpec{{ID: "retry-429", Kind: FailureModelHTTP, RequestIndex: 2, StatusCode: http.StatusTooManyRequests}}
	suite, _ = SealSuite(suite)
	if err := ValidateSuite(suite); err != nil {
		t.Fatalf("failure injection on a retry call was rejected: %v", err)
	}
}

func TestValidateWebSuiteRejectsCredentialAndEffectBoundaryViolations(t *testing.T) {
	valid := webFixtureSuite(t)
	if err := ValidateSuite(valid); err != nil {
		t.Fatalf("valid web suite rejected: %v", err)
	}
	restricted := webFixtureSuite(t)
	restricted.Cases[0].WebPrincipal = &WebPrincipalSpec{LoginIDEnv: "DOMAINRY_EVALUATION_VIEWER_LOGIN_ID", PasswordEnv: "DOMAINRY_EVALUATION_VIEWER_PASSWORD"}
	restricted, _ = SealSuite(restricted)
	if err := ValidateSuite(restricted); err != nil {
		t.Fatalf("valid case principal rejected: %v", err)
	}
	tests := []struct {
		name   string
		change func(*Suite)
		want   string
	}{
		{
			name: "missing capability preflight",
			change: func(suite *Suite) {
				suite.Web.CapabilityChecks = nil
			},
			want: "startup contract",
		},
		{
			name: "invalid capability assertion",
			change: func(suite *Suite) {
				suite.Web.CapabilityChecks[0].Assertions[0].Operator = "execute"
			},
			want: "capability check",
		},
		{
			name: "case capability duplicates suite capability",
			change: func(suite *Suite) {
				suite.Cases[0].WebCapabilityChecks = []WebCapabilityCheck{{
					ID: "interactive-agent", Path: "/capabilities", ExpectedStatus: []int{200},
					Assertions: []WebCapabilityAssertion{{Path: "agent_tasks", Operator: WebCapabilityNonempty}},
				}}
			},
			want: "capability check",
		},
		{
			name: "literal credential environment",
			change: func(suite *Suite) {
				suite.Web.Environment["APP_PASSWORD"] = "literal-secret"
			},
			want: "may contain a credential",
		},
		{
			name: "case environment collides with suite environment",
			change: func(suite *Suite) {
				suite.Cases[0].WebEnvironment = map[string]string{"APP_ADDRESS": "127.0.0.1"}
			},
			want: "web environment",
		},
		{
			name: "case environment embeds a credential",
			change: func(suite *Suite) {
				suite.Cases[0].WebEnvironment = map[string]string{"APP_CASE_PASSWORD": "literal-secret"}
			},
			want: "may contain a credential",
		},
		{
			name: "credential alias from login identity",
			change: func(suite *Suite) {
				suite.Web.Environment["APP_ACCESS_TOKEN"] = "${login_id}"
			},
			want: "may contain a credential",
		},
		{
			name: "reserved process environment",
			change: func(suite *Suite) {
				suite.Web.Environment["HOME"] = "${run_root}"
			},
			want: "environment",
		},
		{
			name: "authorization override",
			change: func(suite *Suite) {
				suite.Cases[0].WebSteps[0].Headers["Authorization"] = "Bearer attacker"
			},
			want: "web step header",
		},
		{
			name: "polling write",
			change: func(suite *Suite) {
				suite.Cases[0].WebSteps[0].Poll = &WebPollSpec{Path: "run.status", Values: []string{"completed"}, IntervalMillis: 10, TimeoutMillis: 100}
			},
			want: "web poll",
		},
		{
			name: "capture before definition",
			change: func(suite *Suite) {
				suite.Cases[0].WebSteps[0].Path = "/agent/runs/${var.run_id}"
			},
			want: "web step",
		},
		{
			name: "undeclared web input",
			change: func(suite *Suite) {
				suite.Cases[0].WebSteps[0].Body = map[string]any{"message": "${input.missing}"}
			},
			want: "web step body",
		},
		{
			name: "web input outside request body",
			change: func(suite *Suite) {
				suite.Cases[0].WebInputs = map[string]FileEvidence{"context": {Path: "inputs/context.txt", SHA256: strings.Repeat("7", 64)}}
				suite.Cases[0].WebSteps[0].Path = "/agent/runs/${input.context}"
			},
			want: "web step",
		},
		{
			name: "too many web inputs",
			change: func(suite *Suite) {
				suite.Cases[0].WebInputs = map[string]FileEvidence{}
				for index := 0; index < 9; index++ {
					suite.Cases[0].WebInputs[fmt.Sprintf("input_%d", index)] = FileEvidence{Path: fmt.Sprintf("inputs/%d.txt", index), SHA256: strings.Repeat("7", 64)}
				}
			},
			want: "evaluation case",
		},
		{
			name: "invalid web input evidence",
			change: func(suite *Suite) {
				suite.Cases[0].WebInputs = map[string]FileEvidence{"context": {Path: "../context.txt", SHA256: "not-a-digest"}}
			},
			want: "evaluation case",
		},
		{
			name: "workspace credential in authorization header",
			change: func(suite *Suite) {
				suite.Web.Login.WorkspaceHeader = "Authorization"
			},
			want: "login projection",
		},
		{
			name: "case principal aliases model credential",
			change: func(suite *Suite) {
				suite.Cases[0].WebPrincipal = &WebPrincipalSpec{LoginIDEnv: "DOMAINRY_EVALUATION_VIEWER_LOGIN_ID", PasswordEnv: suite.Model.CredentialEnv}
			},
			want: "web principal",
		},
		{
			name: "execution budget aliases model environment",
			change: func(suite *Suite) {
				suite.Web.ExecutionEnvironment.MaxSteps = suite.Web.ModelEnvironment.Model
			},
			want: "execution environment",
		},
		{
			name: "unknown tool call observation step",
			change: func(suite *Suite) {
				suite.Cases[0].WebObservation.ToolCallEvidence[0].StepID = "missing"
			},
			want: "tool-call evidence",
		},
		{
			name: "missing human intervention evidence",
			change: func(suite *Suite) {
				suite.Cases[0].WebObservation.HumanInterventionEvidence = nil
			},
			want: "human-intervention evidence",
		},
		{
			name: "duplicate tool call evidence source",
			change: func(suite *Suite) {
				suite.Cases[0].WebObservation.ToolCallEvidence = append(suite.Cases[0].WebObservation.ToolCallEvidence, suite.Cases[0].WebObservation.ToolCallEvidence[0])
			},
			want: "tool-call evidence",
		},
		{
			name: "too many tool call evidence paths on one step",
			change: func(suite *Suite) {
				suite.Cases[0].WebObservation.ToolCallEvidence = append(suite.Cases[0].WebObservation.ToolCallEvidence,
					WebMetricEvidence{StepID: "get", Path: "run.usage.tool_calls"},
					WebMetricEvidence{StepID: "get", Path: "run.metrics.tool_calls"},
				)
			},
			want: "tool-call evidence",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			suite := webFixtureSuite(t)
			test.change(&suite)
			suite, _ = SealSuite(suite)
			if err := ValidateSuite(suite); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("invalid web suite was accepted: %v", err)
			}
		})
	}
}

func webFixtureSuite(t *testing.T) Suite {
	t.Helper()
	suite := fixtureSuite(t)
	suite.ID = "enterprise-web-v1"
	suite.Surface = SurfaceWeb
	suite.ScorerVersion = CurrentWebScorer
	suite.Agents = append([]AgentSpec(nil), suite.Agents...)
	for index := range suite.Agents {
		suite.Agents[index].Kind = AgentWeb
		suite.Agents[index].ProfileVersion = suite.Agents[index].ID + "-enterprise-v1"
		suite.Agents[index].AdapterVersion = "enterprise-web-v1"
	}
	suite.Cases = append([]CaseSpec(nil), suite.Cases...)
	suite.Cases[0].AllowedChangePrefixes = nil
	suite.Cases[0].WebExpectation = &FileEvidence{Path: "expectations/case-1.json", SHA256: strings.Repeat("6", 64)}
	suite.Cases[0].WebSteps = []WebStep{
		{ID: "start", Method: "POST", Path: "/agent/runs", Headers: map[string]string{"Idempotency-Key": "${session_id}"}, Body: map[string]any{"message": "${prompt}"}, ExpectedStatus: []int{200}, Captures: map[string]string{"run_id": "run.id"}},
		{ID: "get", Method: "GET", Path: "/agent/runs/${var.run_id}", ExpectedStatus: []int{200}, Poll: &WebPollSpec{Path: "run.status", Values: []string{"completed", "failed"}, IntervalMillis: 10, TimeoutMillis: 1_000}},
	}
	suite.Cases[0].WebObservation = &WebObservationSpec{
		StepID: "get", StatusPath: "run.status", CompletedValues: []string{"completed"}, ErrorPath: "run.error_code",
		ModelCallsPath: "run.usage.model_calls", ToolCallEvidence: []WebMetricEvidence{{StepID: "get", Path: "run.tool_call_count"}}, InputTokensPath: "run.usage.input_tokens", OutputTokensPath: "run.usage.output_tokens",
		HumanInterventionEvidence: []WebMetricEvidence{{StepID: "get", Path: "run.usage.human_interventions"}},
	}
	suite.Web = &WebSpec{
		StartupTimeoutMillis: 10_000, ReadinessPath: "/health",
		CapabilityChecks: []WebCapabilityCheck{{
			ID: "interactive-agent", Path: "/api/discovery/schema/administration", ExpectedStatus: []int{200},
			Assertions: []WebCapabilityAssertion{{Path: "agent_entrypoints", Operator: WebCapabilityNonempty}},
		}},
		Environment: map[string]string{"APP_ADDRESS": "${address}", "APP_DATABASE": "${database_path}"},
		ModelEnvironment: WebModelEnvironment{
			Provider: "APP_MODEL_PROVIDER", Protocol: "APP_MODEL_PROTOCOL", Model: "APP_MODEL", Fingerprint: "APP_MODEL_FINGERPRINT",
			BaseURL: "APP_MODEL_BASE_URL", Credential: "APP_MODEL_API_KEY", Reasoning: "APP_MODEL_REASONING", ContextTokens: "APP_MODEL_CONTEXT_TOKENS", OutputTokens: "APP_MODEL_OUTPUT_TOKENS",
		},
		ExecutionEnvironment: WebExecutionEnvironment{MaxSteps: "APP_MAX_STEPS", MaxToolCalls: "APP_MAX_TOOL_CALLS", TimeoutMillis: "APP_TIMEOUT_MS"},
		Login: WebLoginSpec{
			Method: "POST", Path: "/api/auth/login", LoginIDEnv: "DOMAINRY_EVALUATION_WEB_LOGIN_ID", PasswordEnv: "DOMAINRY_EVALUATION_WEB_LOGIN_PASSWORD",
			LoginIDField: "login", PasswordField: "password", TokenPath: "session.access_token", TokenHeader: "Authorization", TokenPrefix: "Bearer ", WorkspacePath: "session.workspace_id", WorkspaceHeader: "X-Workspace-ID",
		},
	}
	sealed, err := SealSuite(suite)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestFreezeSuiteAssetsPinsFilesAndRejectsSilentDrift(t *testing.T) {
	base := t.TempDir()
	pricing := writeTestPricingEvidence(t, base, "frontier", "frontier-v1")
	for _, path := range []string{"bin/control", "bin/domainry-agent-headless", "bin/verifier"} {
		absolute := filepath.Join(base, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(absolute, []byte(path), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	repository := filepath.Join(base, "fixtures", "case-1")
	if err := os.MkdirAll(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repository, "input.txt"), []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(base, "prompts", "case-1.txt")
	if err := os.MkdirAll(filepath.Dir(prompt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prompt, []byte("repair the fixture"), 0o600); err != nil {
		t.Fatal(err)
	}

	suite := fixtureSuite(t)
	suite.Pricing = pricing
	suite.Pricing.Evidence.SHA256 = ""
	for index := range suite.Agents {
		suite.Agents[index].ArtifactSHA256 = ""
	}
	suite.Cases[0].Repository.SHA256 = ""
	suite.Cases[0].Prompt.SHA256 = ""
	suite.Cases[0].Verifier.ArtifactSHA256 = ""
	suite.DatasetSHA256, suite.MethodSHA256 = "", ""
	frozen, err := FreezeSuiteAssets(suite, base)
	if err != nil {
		t.Fatal(err)
	}
	if err = ValidateSuite(frozen); err != nil {
		t.Fatalf("frozen suite is invalid: %v", err)
	}
	if err = os.WriteFile(prompt, []byte("changed task"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = FreezeSuiteAssets(frozen, base); err == nil || !strings.Contains(err.Error(), "hash drifted") {
		t.Fatalf("silent asset drift was accepted: %v", err)
	}
}

func TestReleaseUsageRequiresEvaluatorOwnedModelTraffic(t *testing.T) {
	observed := Usage{Steps: 2, ModelOperations: 2, ModelCalls: 2, ModelToolCalls: 3, InputTokens: 100, OutputTokens: 20, CacheReadTokens: 10, CacheWriteTokens: 5}
	recorded := observed
	recorded.ModelToolCalls = 2
	if releaseUsageMatches(SurfaceWeb, observed, recorded) {
		t.Fatal("release accepted model-issued tool-call drift")
	}
	recorded = observed
	recorded.ToolCalls = 99
	if !releaseUsageMatches(SurfaceWeb, observed, recorded) {
		t.Fatal("release incorrectly treated product-reported executions as model traffic")
	}
	recorded = observed
	recorded.ModelOperations++
	if releaseUsageMatches(SurfaceWeb, observed, recorded) {
		t.Fatal("Web release accepted model-operation drift")
	}
	recorded = observed
	recorded.InputTokens++
	if releaseUsageMatches(SurfaceWeb, observed, recorded) {
		t.Fatal("Web release accepted token drift")
	}
	recorded = observed
	recorded.Steps++
	if releaseUsageMatches(SurfaceWeb, observed, recorded) {
		t.Fatal("Web release accepted execution-step drift")
	}
	if !releaseUsageMatches(SurfaceWorkspace, observed, recorded) {
		t.Fatal("workspace release incorrectly replaced trajectory step evidence")
	}
}
