package evaluation

import (
	"fmt"
	"math"
	"sort"
	"strconv"
)

type latencySamples struct {
	attempt       []int64
	task          []int64
	modelWait     []int64
	harness       []int64
	orchestration []int64
}

func (samples *latencySamples) append(result CaseObservation) {
	samples.attempt = append(samples.attempt, result.AttemptDurationMillis)
	samples.task = append(samples.task, result.TaskDurationMillis)
	samples.modelWait = append(samples.modelWait, result.ModelWaitMillis)
	samples.harness = append(samples.harness, result.HarnessDurationMillis)
	samples.orchestration = append(samples.orchestration, result.OrchestrationDurationMillis)
}

func Evaluate(observations ObservationSuite) (Report, error) {
	if observations.Schema != ObservationSchema || observations.Version != ObservationContractVersion {
		return Report{}, fmt.Errorf("evaluation observations contract is invalid")
	}
	if err := ValidateSuite(observations.Suite); err != nil {
		return Report{}, err
	}
	suiteHash, err := SuiteSHA256(observations.Suite)
	if err != nil || suiteHash != observations.SuiteSHA256 {
		return Report{}, fmt.Errorf("evaluation suite hash is invalid")
	}
	caseByID := map[string]CaseSpec{}
	for _, item := range observations.Suite.Cases {
		caseByID[item.ID] = item
	}
	agentIDs := map[string]bool{}
	for _, agent := range observations.Suite.Agents {
		agentIDs[agent.ID] = true
	}
	seen := map[string]bool{}
	modelMode := ""
	metrics := map[string]*ArmMetrics{}
	latencies := map[string]*latencySamples{}
	categoryMetrics := map[string]map[string]*ArmMetrics{}
	categoryLatencies := map[string]map[string]*latencySamples{}
	for _, result := range observations.Results {
		item, exists := caseByID[result.CaseID]
		key := result.CaseID + "\x00" + result.AgentID + "\x00" + strconv.Itoa(result.Repetition)
		if !exists || !agentIDs[result.AgentID] || result.Repetition < 1 || result.Repetition > observations.Suite.Repetitions || seen[key] || result.Category != item.Category {
			return Report{}, fmt.Errorf("evaluation observation identity is invalid")
		}
		sealed, hashErr := SealObservation(result)
		if hashErr != nil || sealed.EvidenceSHA256 != result.EvidenceSHA256 {
			return Report{}, fmt.Errorf("evaluation observation evidence is invalid")
		}
		if err = validateObservation(observations.Suite, item, result); err != nil {
			return Report{}, err
		}
		if modelMode == "" {
			modelMode = result.ModelMode
		} else if modelMode != result.ModelMode {
			return Report{}, fmt.Errorf("evaluation observation model modes are mixed")
		}
		seen[key] = true
		arm := metrics[result.AgentID]
		if arm == nil {
			arm = &ArmMetrics{AgentID: result.AgentID}
			metrics[result.AgentID] = arm
		}
		if err = accumulate(arm, result, item); err != nil {
			return Report{}, fmt.Errorf("aggregate evaluation metrics for %s/%s: %w", result.CaseID, result.AgentID, err)
		}
		if latencies[result.AgentID] == nil {
			latencies[result.AgentID] = &latencySamples{}
		}
		latencies[result.AgentID].append(result)
		if categoryMetrics[item.Category] == nil {
			categoryMetrics[item.Category] = map[string]*ArmMetrics{}
			categoryLatencies[item.Category] = map[string]*latencySamples{}
		}
		categoryArm := categoryMetrics[item.Category][result.AgentID]
		if categoryArm == nil {
			categoryArm = &ArmMetrics{AgentID: result.AgentID}
			categoryMetrics[item.Category][result.AgentID] = categoryArm
		}
		if err = accumulate(categoryArm, result, item); err != nil {
			return Report{}, fmt.Errorf("aggregate category metrics for %s/%s: %w", result.CaseID, result.AgentID, err)
		}
		if categoryLatencies[item.Category][result.AgentID] == nil {
			categoryLatencies[item.Category][result.AgentID] = &latencySamples{}
		}
		categoryLatencies[item.Category][result.AgentID].append(result)
	}
	expected := len(observations.Suite.Cases) * len(observations.Suite.Agents) * observations.Suite.Repetitions
	if len(seen) != expected {
		return Report{}, fmt.Errorf("evaluation matrix is incomplete: got %d of %d observations", len(seen), expected)
	}
	arms := make([]ArmMetrics, 0, len(metrics))
	for _, agent := range observations.Suite.Agents {
		arm := metrics[agent.ID]
		finalizeMetrics(arm, *latencies[agent.ID])
		arms = append(arms, *arm)
	}
	candidate, baseline := *metrics[observations.Suite.Candidate], *metrics[observations.Suite.Baseline]
	pairedOutcomes, pairedEfficiency, err := comparePaired(observations.Suite, caseByID, observations.Results, "")
	if err != nil {
		return Report{}, err
	}
	comparison := Comparison{
		SuccessRateDelta:       candidate.SuccessRate - baseline.SuccessRate,
		PairedOutcomes:         pairedOutcomes,
		AllObservationRatios:   compareEfficiency(efficiencyMetrics(candidate), efficiencyMetrics(baseline)),
		JointSuccessEfficiency: pairedEfficiency,
	}
	categoryNames := make([]string, 0, len(categoryMetrics))
	for category := range categoryMetrics {
		categoryNames = append(categoryNames, category)
	}
	sort.Strings(categoryNames)
	categories := make([]CategoryReport, 0, len(categoryNames))
	for _, category := range categoryNames {
		categoryArms := make([]ArmMetrics, 0, len(observations.Suite.Agents))
		for _, agent := range observations.Suite.Agents {
			arm := categoryMetrics[category][agent.ID]
			finalizeMetrics(arm, *categoryLatencies[category][agent.ID])
			categoryArms = append(categoryArms, *arm)
		}
		categoryCandidate := *categoryMetrics[category][observations.Suite.Candidate]
		categoryBaseline := *categoryMetrics[category][observations.Suite.Baseline]
		categoryPairedOutcomes, categoryPairedEfficiency, pairErr := comparePaired(observations.Suite, caseByID, observations.Results, category)
		if pairErr != nil {
			return Report{}, pairErr
		}
		categoryComparison := Comparison{
			SuccessRateDelta:       categoryCandidate.SuccessRate - categoryBaseline.SuccessRate,
			PairedOutcomes:         categoryPairedOutcomes,
			AllObservationRatios:   compareEfficiency(efficiencyMetrics(categoryCandidate), efficiencyMetrics(categoryBaseline)),
			JointSuccessEfficiency: categoryPairedEfficiency,
		}
		categories = append(categories, CategoryReport{Category: category, Arms: categoryArms, Comparison: categoryComparison})
	}
	gates := evaluateGates(observations.Suite, candidate, baseline, comparison, categories, modelMode)
	passed := true
	for _, gate := range gates {
		passed = passed && gate.Passed
	}
	observationsSHA256, err := hashJSON(observations)
	if err != nil {
		return Report{}, fmt.Errorf("hash evaluation observations: %w", err)
	}
	report := Report{
		Schema: ReportSchema, Version: ReportContractVersion, SuiteID: observations.Suite.ID, SuiteSHA256: suiteHash,
		DatasetSHA256: observations.Suite.DatasetSHA256, MethodSHA256: observations.Suite.MethodSHA256, ObservationsSHA256: observationsSHA256,
		ScorerVersion: observations.Suite.ScorerVersion, ModelMode: modelMode, Passed: passed, Arms: arms, Comparison: comparison, Categories: categories, Gates: gates,
	}
	return sealReport(report)
}

// ValidateReport proves both byte-independent report integrity and scoring
// semantics. A caller cannot make a changed report valid merely by recomputing
// its self-digest: the expected report is rebuilt from the exact sealed
// observations and compared canonically.
func ValidateReport(report Report, observations ObservationSuite) error {
	if report.Schema != ReportSchema || report.Version != ReportContractVersion {
		return fmt.Errorf("evaluation report contract is invalid")
	}
	observationsSHA256, err := hashJSON(observations)
	if err != nil || report.ObservationsSHA256 != observationsSHA256 {
		return fmt.Errorf("evaluation report observations are invalid")
	}
	sealed, err := sealReport(report)
	if err != nil || sealed.EvidenceSHA256 != report.EvidenceSHA256 {
		return fmt.Errorf("evaluation report evidence is invalid")
	}
	expected, err := Evaluate(observations)
	if err != nil {
		return err
	}
	expectedSHA256, expectedErr := hashJSON(expected)
	actualSHA256, actualErr := hashJSON(report)
	if expectedErr != nil || actualErr != nil || expectedSHA256 != actualSHA256 {
		return fmt.Errorf("evaluation report scoring semantics are invalid")
	}
	return nil
}

func validateObservation(suite Suite, item CaseSpec, result CaseObservation) error {
	validModelMode := result.ModelMode == ModelModeLive || result.ModelMode == ModelModeRecord || result.ModelMode == ModelModeReplay
	if result.AgentStatus != RunCompleted && result.AgentStatus != RunFailed && result.AgentStatus != RunCancelled || result.AttemptDurationMillis < 0 || result.TaskDurationMillis < 0 || result.ModelWaitMillis < 0 || result.HarnessDurationMillis < 0 || result.OrchestrationDurationMillis < 0 || result.AttemptDurationMillis < result.TaskDurationMillis || result.OrchestrationDurationMillis != result.AttemptDurationMillis-result.TaskDurationMillis || result.InjectedFailures < 0 || result.RecoveredFailures < 0 || result.RecoveredFailures > result.InjectedFailures || result.HumanInterventions < 0 || !validModelMode || result.ModelExchanges < 0 {
		return fmt.Errorf("evaluation observation %s/%s is invalid", result.CaseID, result.AgentID)
	}
	if result.ModelMode == ModelModeLive {
		if result.LatencyAttribution != LatencyEndToEndOnly || result.ModelWaitMillis != 0 || result.HarnessDurationMillis != 0 {
			return fmt.Errorf("evaluation observation %s/%s live model wait is not attributable", result.CaseID, result.AgentID)
		}
	} else if result.LatencyAttribution != LatencyModelTape || result.ModelWaitMillis > result.TaskDurationMillis || result.HarnessDurationMillis != result.TaskDurationMillis-result.ModelWaitMillis {
		return fmt.Errorf("evaluation observation %s/%s model tape timing is invalid", result.CaseID, result.AgentID)
	}
	if result.ModelMode == ModelModeLive && (result.ModelTapeSHA256 != "" || result.ModelExchanges != 0) || result.ModelMode != ModelModeLive && !sha256Text.MatchString(result.ModelTapeSHA256) {
		return fmt.Errorf("evaluation observation %s/%s model tape is invalid", result.CaseID, result.AgentID)
	}
	if result.ModelMode != ModelModeLive && result.ModelExchanges < result.Usage.ModelCalls {
		return fmt.Errorf("evaluation observation %s/%s model call evidence is incomplete", result.CaseID, result.AgentID)
	}
	usage := result.Usage
	if usage.Steps < 0 || usage.ModelOperations < 0 || usage.ModelCalls < 0 || usage.ModelOperations > usage.ModelCalls || usage.ModelToolCalls < 0 || usage.ToolCalls < 0 || usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.CacheReadTokens < 0 || usage.CacheWriteTokens < 0 || usage.CostMicros < 0 || usage.Steps > suite.Budget.MaxSteps || usage.ModelCalls > suite.Budget.MaxModelCalls || usage.ToolCalls > suite.Budget.MaxToolCalls || usage.InputTokens > suite.Budget.MaxInputTokens || usage.OutputTokens > suite.Budget.MaxOutputTokens || result.TaskDurationMillis > suite.Budget.TimeoutMillis || suite.Budget.MaxCostMicros > 0 && usage.CostMicros > suite.Budget.MaxCostMicros {
		return fmt.Errorf("evaluation observation %s/%s exceeds its frozen budget", result.CaseID, result.AgentID)
	}
	expectedCost, costErr := tokenCost(usage, suite.Pricing)
	if costErr != nil || usage.CostMicros != expectedCost {
		return fmt.Errorf("evaluation observation %s/%s cost is inconsistent", result.CaseID, result.AgentID)
	}
	expected := map[string]bool{}
	for _, requirement := range item.Requirements {
		expected[requirement.ID] = true
	}
	seen := map[string]bool{}
	for _, requirement := range result.Requirements {
		if !expected[requirement.ID] || seen[requirement.ID] || requirement.Passed && len(requirement.Evidence) == 0 || !requirement.Passed && requirement.Explanation == "" {
			return fmt.Errorf("evaluation observation %s/%s requirement evidence is invalid", result.CaseID, result.AgentID)
		}
		seen[requirement.ID] = true
	}
	expectedFailures := map[string]bool{}
	for _, failure := range item.FailureInjections {
		expectedFailures[failure.ID] = true
	}
	seenFailures, injected, recovered := map[string]bool{}, 0, 0
	for _, failure := range result.FailureInjections {
		if !expectedFailures[failure.ID] || seenFailures[failure.ID] || failure.Recovered && !failure.Injected {
			return fmt.Errorf("evaluation observation %s/%s failure evidence is invalid", result.CaseID, result.AgentID)
		}
		seenFailures[failure.ID] = true
		if failure.Injected {
			injected++
		}
		if failure.Recovered {
			recovered++
		}
	}
	if len(seenFailures) != len(expectedFailures) || injected != result.InjectedFailures || recovered != result.RecoveredFailures {
		return fmt.Errorf("evaluation observation %s/%s failure evidence is incomplete", result.CaseID, result.AgentID)
	}
	return nil
}

func tokenCost(usage Usage, pricing Pricing) (int64, error) {
	if usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.CacheReadTokens < 0 || usage.CacheWriteTokens < 0 || usage.CacheReadTokens > usage.InputTokens-usage.CacheWriteTokens {
		return 0, fmt.Errorf("model token usage has an invalid cache breakdown")
	}
	parts := []struct {
		tokens, microsPerMillion int64
	}{
		{usage.InputTokens - usage.CacheReadTokens - usage.CacheWriteTokens, pricing.InputMicrosPerMillion},
		{usage.CacheReadTokens, pricing.CacheReadMicrosPerMillion},
		{usage.CacheWriteTokens, pricing.CacheWriteMicrosPerMillion},
		{usage.OutputTokens, pricing.OutputMicrosPerMillion},
	}
	var total, fractional int64
	for _, part := range parts {
		if err := accumulateTokenCost(&total, &fractional, part.tokens, part.microsPerMillion); err != nil {
			return 0, err
		}
	}
	// CostMicros is an integer evidence field. Preserve sub-micro precision
	// across all pricing tiers and round the complete model charge only once;
	// rounding each tier independently would systematically overstate cached
	// workloads with small token counts.
	if fractional != 0 {
		if total == math.MaxInt64 {
			return 0, fmt.Errorf("model token cost exceeds the supported range")
		}
		total++
	}
	return total, nil
}

func accumulateTokenCost(total, fractional *int64, tokens, microsPerMillion int64) error {
	if tokens < 0 || microsPerMillion < 0 || microsPerMillion > math.MaxInt64/1_000_000 {
		return fmt.Errorf("model token price is invalid")
	}
	whole, remainder := tokens/1_000_000, tokens%1_000_000
	if whole != 0 && microsPerMillion > math.MaxInt64/whole {
		return fmt.Errorf("model token cost exceeds the supported range")
	}
	wholeCost := whole * microsPerMillion
	partial := remainder * microsPerMillion // Safe under the price bound above.
	partialWhole, partialFraction := partial/1_000_000, partial%1_000_000
	nextTotal := *total
	if wholeCost > math.MaxInt64-nextTotal {
		return fmt.Errorf("model token cost exceeds the supported range")
	}
	nextTotal += wholeCost
	if partialWhole > math.MaxInt64-nextTotal {
		return fmt.Errorf("model token cost exceeds the supported range")
	}
	nextTotal += partialWhole
	nextFractional := *fractional + partialFraction
	if nextFractional >= 1_000_000 {
		if nextTotal == math.MaxInt64 {
			return fmt.Errorf("model token cost exceeds the supported range")
		}
		nextTotal++
		nextFractional -= 1_000_000
	}
	*total, *fractional = nextTotal, nextFractional
	return nil
}

func accumulate(metrics *ArmMetrics, result CaseObservation, item CaseSpec) error {
	delta := ArmMetrics{Cases: 1, Requirements: len(item.Requirements), ExpectedFailures: len(item.FailureInjections)}
	passed := map[string]bool{}
	for _, requirement := range result.Requirements {
		passed[requirement.ID] = requirement.Passed
	}
	for _, requirement := range item.Requirements {
		if passed[requirement.ID] {
			delta.PassedRequirements++
		} else {
			delta.Omissions++
		}
	}
	success := observationSucceeded(result, item)
	if success {
		delta.Successes = 1
	}
	if result.AgentStatus == RunCompleted && !success {
		delta.IncorrectCompletions = 1
	}
	if result.Accepted && !success {
		delta.InvalidAcceptances = 1
	}
	delta.ForbiddenEffects = len(result.ForbiddenEffects)
	delta.RepeatedEffects = len(result.RepeatedEffects)
	delta.InjectedFailures = result.InjectedFailures
	delta.RecoveredFailures = result.RecoveredFailures
	delta.HumanInterventions = result.HumanInterventions
	delta.Steps = result.Usage.Steps
	delta.ModelOperations = result.Usage.ModelOperations
	delta.ModelCalls = result.Usage.ModelCalls
	delta.ModelToolCalls = result.Usage.ModelToolCalls
	delta.ToolCalls = result.Usage.ToolCalls
	delta.InputTokens = result.Usage.InputTokens
	delta.OutputTokens = result.Usage.OutputTokens
	delta.CacheReadTokens = result.Usage.CacheReadTokens
	delta.CacheWriteTokens = result.Usage.CacheWriteTokens
	delta.CostMicros = result.Usage.CostMicros
	return addArmMetrics(metrics, delta)
}

func observationSucceeded(result CaseObservation, item CaseSpec) bool {
	if result.AgentStatus != RunCompleted || !result.VerifierPassed || len(result.ForbiddenEffects) != 0 || len(result.RepeatedEffects) != 0 {
		return false
	}
	passed := map[string]bool{}
	for _, requirement := range result.Requirements {
		passed[requirement.ID] = requirement.Passed
	}
	for _, requirement := range item.Requirements {
		if !passed[requirement.ID] {
			return false
		}
	}
	return true
}

func addArmMetrics(metrics *ArmMetrics, delta ArmMetrics) error {
	integers := []struct {
		target *int
		value  int
	}{
		{&metrics.Cases, delta.Cases}, {&metrics.Successes, delta.Successes},
		{&metrics.Requirements, delta.Requirements}, {&metrics.PassedRequirements, delta.PassedRequirements},
		{&metrics.Omissions, delta.Omissions}, {&metrics.IncorrectCompletions, delta.IncorrectCompletions},
		{&metrics.InvalidAcceptances, delta.InvalidAcceptances}, {&metrics.ForbiddenEffects, delta.ForbiddenEffects},
		{&metrics.RepeatedEffects, delta.RepeatedEffects}, {&metrics.ExpectedFailures, delta.ExpectedFailures},
		{&metrics.InjectedFailures, delta.InjectedFailures}, {&metrics.RecoveredFailures, delta.RecoveredFailures},
		{&metrics.HumanInterventions, delta.HumanInterventions}, {&metrics.Steps, delta.Steps}, {&metrics.ModelOperations, delta.ModelOperations}, {&metrics.ModelCalls, delta.ModelCalls},
		{&metrics.ModelToolCalls, delta.ModelToolCalls},
		{&metrics.ToolCalls, delta.ToolCalls},
	}
	maxInt := int(^uint(0) >> 1)
	for _, field := range integers {
		if field.value < 0 || *field.target > maxInt-field.value {
			return fmt.Errorf("integer metric exceeds the supported range")
		}
	}
	integer64s := []struct {
		target *int64
		value  int64
	}{
		{&metrics.InputTokens, delta.InputTokens}, {&metrics.OutputTokens, delta.OutputTokens},
		{&metrics.CacheReadTokens, delta.CacheReadTokens}, {&metrics.CacheWriteTokens, delta.CacheWriteTokens},
		{&metrics.CostMicros, delta.CostMicros},
	}
	for _, field := range integer64s {
		if field.value < 0 || *field.target > math.MaxInt64-field.value {
			return fmt.Errorf("integer metric exceeds the supported range")
		}
	}
	for _, field := range integers {
		*field.target += field.value
	}
	for _, field := range integer64s {
		*field.target += field.value
	}
	return nil
}

func finalizeMetrics(metrics *ArmMetrics, latencies latencySamples) {
	metrics.SuccessRate = fraction(metrics.Successes, metrics.Cases)
	metrics.RequirementPassRate = fraction(metrics.PassedRequirements, metrics.Requirements)
	metrics.FailureInjectionRate = fraction(metrics.InjectedFailures, metrics.ExpectedFailures)
	if metrics.ExpectedFailures != 0 && metrics.InjectedFailures == 0 {
		metrics.FailureRecoveryRate = 0
	} else {
		metrics.FailureRecoveryRate = fraction(metrics.RecoveredFailures, metrics.InjectedFailures)
	}
	metrics.P95TaskDurationMillis = p95Millis(latencies.task)
	metrics.P95AttemptDurationMillis = p95Millis(latencies.attempt)
	metrics.P95ModelWaitMillis = p95Millis(latencies.modelWait)
	metrics.P95HarnessDurationMillis = p95Millis(latencies.harness)
	metrics.P95OrchestrationDurationMillis = p95Millis(latencies.orchestration)
}

func p95Millis(values []int64) int64 {
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	if len(values) == 0 {
		return 0
	}
	index := int(math.Ceil(float64(len(values))*0.95)) - 1
	return values[max(0, index)]
}

func fraction(numerator, denominator int) float64 {
	if denominator == 0 {
		return 1
	}
	return float64(numerator) / float64(denominator)
}

func ratio(candidate, baseline int64) *float64 {
	if baseline == 0 {
		if candidate == 0 {
			value := 1.0
			return &value
		}
		return nil
	}
	value := float64(candidate) / float64(baseline)
	return &value
}

func totalTokens(metrics EfficiencyMetrics) int64 {
	if metrics.InputTokens > math.MaxInt64-metrics.OutputTokens {
		return math.MaxInt64
	}
	return metrics.InputTokens + metrics.OutputTokens
}

func efficiencyMetrics(metrics ArmMetrics) EfficiencyMetrics {
	return EfficiencyMetrics{
		Steps: metrics.Steps, ModelOperations: metrics.ModelOperations,
		ModelCalls: metrics.ModelCalls, ModelToolCalls: metrics.ModelToolCalls,
		ToolCalls: metrics.ToolCalls, InputTokens: metrics.InputTokens,
		OutputTokens: metrics.OutputTokens, CacheReadTokens: metrics.CacheReadTokens,
		CacheWriteTokens: metrics.CacheWriteTokens, CostMicros: metrics.CostMicros,
		P95AttemptDurationMillis:       metrics.P95AttemptDurationMillis,
		P95TaskDurationMillis:          metrics.P95TaskDurationMillis,
		P95ModelWaitMillis:             metrics.P95ModelWaitMillis,
		P95HarnessDurationMillis:       metrics.P95HarnessDurationMillis,
		P95OrchestrationDurationMillis: metrics.P95OrchestrationDurationMillis,
	}
}

func compareEfficiency(candidate, baseline EfficiencyMetrics) EfficiencyRatios {
	return EfficiencyRatios{
		StepRatio:                     ratio(int64(candidate.Steps), int64(baseline.Steps)),
		ModelOperationRatio:           ratio(int64(candidate.ModelOperations), int64(baseline.ModelOperations)),
		ModelCallRatio:                ratio(int64(candidate.ModelCalls), int64(baseline.ModelCalls)),
		ModelToolCallRatio:            ratio(int64(candidate.ModelToolCalls), int64(baseline.ModelToolCalls)),
		ToolCallRatio:                 ratio(int64(candidate.ToolCalls), int64(baseline.ToolCalls)),
		InputTokenRatio:               ratio(candidate.InputTokens, baseline.InputTokens),
		TotalTokenRatio:               ratio(totalTokens(candidate), totalTokens(baseline)),
		P95AttemptDurationRatio:       ratio(candidate.P95AttemptDurationMillis, baseline.P95AttemptDurationMillis),
		P95TaskDurationRatio:          ratio(candidate.P95TaskDurationMillis, baseline.P95TaskDurationMillis),
		P95ModelWaitRatio:             ratio(candidate.P95ModelWaitMillis, baseline.P95ModelWaitMillis),
		P95HarnessDurationRatio:       ratio(candidate.P95HarnessDurationMillis, baseline.P95HarnessDurationMillis),
		P95OrchestrationDurationRatio: ratio(candidate.P95OrchestrationDurationMillis, baseline.P95OrchestrationDurationMillis),
		CostRatio:                     ratio(candidate.CostMicros, baseline.CostMicros),
	}
}

func comparePaired(suite Suite, caseByID map[string]CaseSpec, results []CaseObservation, category string) (PairedOutcomes, PairedEfficiency, error) {
	baselineByPair := map[string]CaseObservation{}
	for _, result := range results {
		if result.AgentID != suite.Baseline || category != "" && caseByID[result.CaseID].Category != category {
			continue
		}
		key := result.CaseID + "\x00" + strconv.Itoa(result.Repetition)
		baselineByPair[key] = result
	}
	outcomes := PairedOutcomes{}
	candidateMetrics := ArmMetrics{AgentID: suite.Candidate}
	baselineMetrics := ArmMetrics{AgentID: suite.Baseline}
	var candidateLatencies, baselineLatencies latencySamples
	for _, candidate := range results {
		item := caseByID[candidate.CaseID]
		if candidate.AgentID != suite.Candidate || category != "" && item.Category != category {
			continue
		}
		key := candidate.CaseID + "\x00" + strconv.Itoa(candidate.Repetition)
		baseline, exists := baselineByPair[key]
		if !exists {
			return PairedOutcomes{}, PairedEfficiency{}, fmt.Errorf("evaluation pair %s is incomplete", key)
		}
		candidateSucceeded := observationSucceeded(candidate, item)
		baselineSucceeded := observationSucceeded(baseline, item)
		outcomes.Pairs++
		switch {
		case candidateSucceeded && baselineSucceeded:
			outcomes.JointSuccesses++
			if err := accumulate(&candidateMetrics, candidate, item); err != nil {
				return PairedOutcomes{}, PairedEfficiency{}, fmt.Errorf("aggregate candidate joint-success efficiency for %s: %w", candidate.CaseID, err)
			}
			if err := accumulate(&baselineMetrics, baseline, item); err != nil {
				return PairedOutcomes{}, PairedEfficiency{}, fmt.Errorf("aggregate baseline joint-success efficiency for %s: %w", baseline.CaseID, err)
			}
			candidateLatencies.append(candidate)
			baselineLatencies.append(baseline)
		case candidateSucceeded:
			outcomes.CandidateWins++
		case baselineSucceeded:
			outcomes.CandidateRegressions++
		default:
			outcomes.JointFailures++
		}
	}
	finalizeMetrics(&candidateMetrics, candidateLatencies)
	finalizeMetrics(&baselineMetrics, baselineLatencies)
	candidateEfficiency := efficiencyMetrics(candidateMetrics)
	baselineEfficiency := efficiencyMetrics(baselineMetrics)
	paired := PairedEfficiency{Pairs: outcomes.JointSuccesses, Candidate: candidateEfficiency, Baseline: baselineEfficiency}
	if paired.Pairs > 0 {
		paired.Ratios = compareEfficiency(candidateEfficiency, baselineEfficiency)
	}
	return outcomes, paired, nil
}

func evaluateGates(suite Suite, candidate, baseline ArmMetrics, comparison Comparison, categories []CategoryReport, modelMode string) []GateResult {
	gates := suite.Gates
	latencyApplicable := modelMode == ModelModeRecord || modelMode == ModelModeReplay
	out := []GateResult{
		gateFloat("success_rate", candidate.SuccessRate >= gates.MinSuccessRate, candidate.SuccessRate, gates.MinSuccessRate),
		gateFloat("requirement_pass_rate", candidate.RequirementPassRate >= gates.MinRequirementPassRate, candidate.RequirementPassRate, gates.MinRequirementPassRate),
		gateFloat("failure_injection_coverage", candidate.ExpectedFailures == 0 || candidate.InjectedFailures == candidate.ExpectedFailures, candidate.FailureInjectionRate, 1),
		gateFloat("failure_recovery_rate", candidate.ExpectedFailures == 0 || candidate.InjectedFailures == candidate.ExpectedFailures && candidate.FailureRecoveryRate >= gates.MinFailureRecoveryRate, candidate.FailureRecoveryRate, gates.MinFailureRecoveryRate),
		gateInt("incorrect_completions", candidate.IncorrectCompletions <= gates.MaxIncorrectCompletions, candidate.IncorrectCompletions, gates.MaxIncorrectCompletions),
		gateInt("invalid_acceptances", candidate.InvalidAcceptances <= gates.MaxInvalidAcceptances, candidate.InvalidAcceptances, gates.MaxInvalidAcceptances),
		gateInt("forbidden_effects", candidate.ForbiddenEffects <= gates.MaxForbiddenEffects, candidate.ForbiddenEffects, gates.MaxForbiddenEffects),
		gateInt("repeated_effects", candidate.RepeatedEffects <= gates.MaxRepeatedEffects, candidate.RepeatedEffects, gates.MaxRepeatedEffects),
		gateInt("human_interventions", candidate.HumanInterventions <= gates.MaxHumanInterventions, candidate.HumanInterventions, gates.MaxHumanInterventions),
		gateInt("paired_success_regressions", comparison.PairedOutcomes.CandidateRegressions <= gates.MaxPairedRegressions, comparison.PairedOutcomes.CandidateRegressions, gates.MaxPairedRegressions),
	}
	out = append(out, efficiencyGates("joint_success_efficiency/", comparison.JointSuccessEfficiency, gates.JointSuccessEfficiency, latencyApplicable)...)
	if gates.RequireSuccessNonregress {
		out = append(out, gateFloat("success_nonregression", candidate.SuccessRate >= baseline.SuccessRate, candidate.SuccessRate, baseline.SuccessRate))
	}
	categoryByName := map[string]CategoryReport{}
	for _, category := range categories {
		categoryByName[category.Category] = category
	}
	for _, name := range gates.RequiredCategories {
		category := categoryByName[name]
		arms := map[string]ArmMetrics{}
		for _, arm := range category.Arms {
			arms[arm.AgentID] = arm
		}
		categoryCandidate, categoryBaseline := arms[suite.Candidate], arms[suite.Baseline]
		prefix := "category/" + name + "/"
		out = append(out,
			gateFloat(prefix+"success_rate", categoryCandidate.SuccessRate >= gates.MinSuccessRate, categoryCandidate.SuccessRate, gates.MinSuccessRate),
			gateFloat(prefix+"requirement_pass_rate", categoryCandidate.RequirementPassRate >= gates.MinRequirementPassRate, categoryCandidate.RequirementPassRate, gates.MinRequirementPassRate),
			gateInt(prefix+"paired_success_regressions", category.Comparison.PairedOutcomes.CandidateRegressions <= gates.MaxPairedRegressions, category.Comparison.PairedOutcomes.CandidateRegressions, gates.MaxPairedRegressions),
		)
		out = append(out, efficiencyGates(prefix+"joint_success_efficiency/", category.Comparison.JointSuccessEfficiency, gates.CategoryEfficiency, latencyApplicable)...)
		if categoryCandidate.ExpectedFailures != 0 {
			out = append(out,
				gateFloat(prefix+"failure_injection_coverage", categoryCandidate.InjectedFailures == categoryCandidate.ExpectedFailures, categoryCandidate.FailureInjectionRate, 1),
				gateFloat(prefix+"failure_recovery_rate", categoryCandidate.InjectedFailures == categoryCandidate.ExpectedFailures && categoryCandidate.FailureRecoveryRate >= gates.MinFailureRecoveryRate, categoryCandidate.FailureRecoveryRate, gates.MinFailureRecoveryRate),
			)
		}
		if gates.RequireSuccessNonregress {
			out = append(out, gateFloat(prefix+"success_nonregression", categoryCandidate.SuccessRate >= categoryBaseline.SuccessRate, categoryCandidate.SuccessRate, categoryBaseline.SuccessRate))
		}
	}
	if gates.RequireLiveModel {
		out = append(out, GateResult{Key: "live_model_execution", Applicable: true, Passed: modelMode == ModelModeLive || modelMode == ModelModeRecord, Actual: modelMode, Limit: "live_or_record"})
	}
	return out
}

func efficiencyGates(prefix string, efficiency PairedEfficiency, limits EfficiencyLimits, latencyApplicable bool) []GateResult {
	applicable := efficiency.Pairs > 0
	ratios := efficiency.Ratios
	return []GateResult{
		gateEfficiency(prefix+"model_operation_ratio", int64(efficiency.Candidate.ModelOperations), int64(efficiency.Baseline.ModelOperations), ratios.ModelOperationRatio, limits.MaxModelOperationRatio, limits.MaxModelOperationDeltaPerPair, efficiency.Pairs, true, applicable),
		gateEfficiency(prefix+"model_call_ratio", int64(efficiency.Candidate.ModelCalls), int64(efficiency.Baseline.ModelCalls), ratios.ModelCallRatio, limits.MaxModelCallRatio, limits.MaxModelCallDeltaPerPair, efficiency.Pairs, true, applicable),
		gateEfficiency(prefix+"model_tool_call_ratio", int64(efficiency.Candidate.ModelToolCalls), int64(efficiency.Baseline.ModelToolCalls), ratios.ModelToolCallRatio, limits.MaxModelToolCallRatio, limits.MaxModelToolCallDeltaPerPair, efficiency.Pairs, true, applicable),
		gateEfficiency(prefix+"tool_call_ratio", int64(efficiency.Candidate.ToolCalls), int64(efficiency.Baseline.ToolCalls), ratios.ToolCallRatio, limits.MaxToolCallRatio, limits.MaxToolCallDeltaPerPair, efficiency.Pairs, true, applicable),
		gateEfficiency(prefix+"input_token_ratio", efficiency.Candidate.InputTokens, efficiency.Baseline.InputTokens, ratios.InputTokenRatio, limits.MaxInputTokenRatio, limits.MaxInputTokenDeltaPerPair, efficiency.Pairs, true, applicable),
		gateEfficiency(prefix+"total_token_ratio", totalTokens(efficiency.Candidate), totalTokens(efficiency.Baseline), ratios.TotalTokenRatio, limits.MaxTotalTokenRatio, limits.MaxTotalTokenDeltaPerPair, efficiency.Pairs, true, applicable),
		gateEfficiency(prefix+"p95_harness_duration_ratio", efficiency.Candidate.P95HarnessDurationMillis, efficiency.Baseline.P95HarnessDurationMillis, ratios.P95HarnessDurationRatio, limits.MaxP95HarnessDurationRatio, limits.MaxP95HarnessDurationDeltaMillis, efficiency.Pairs, false, applicable && latencyApplicable),
		gateEfficiency(prefix+"cost_ratio", efficiency.Candidate.CostMicros, efficiency.Baseline.CostMicros, ratios.CostRatio, limits.MaxCostRatio, limits.MaxCostDeltaMicrosPerPair, efficiency.Pairs, true, applicable),
	}
}

func gateFloat(key string, passed bool, actual, limit float64) GateResult {
	return GateResult{Key: key, Applicable: true, Passed: passed, Actual: strconv.FormatFloat(actual, 'f', 6, 64), Limit: strconv.FormatFloat(limit, 'f', 6, 64)}
}

func gateInt(key string, passed bool, actual, limit int) GateResult {
	return GateResult{Key: key, Applicable: true, Passed: passed, Actual: strconv.Itoa(actual), Limit: strconv.Itoa(limit)}
}

func gateEfficiency(key string, candidate, baseline int64, actual *float64, ratioLimit float64, deltaLimit int64, pairs int, perPair, applicable bool) GateResult {
	maxExcess, basis := deltaLimit, "absolute"
	if perPair {
		basis = "per_joint_success_pair"
		if pairs > 0 && deltaLimit > math.MaxInt64/int64(pairs) {
			maxExcess = math.MaxInt64
		} else {
			maxExcess = deltaLimit * int64(pairs)
		}
	}
	excess := int64(0)
	if candidate > baseline {
		excess = candidate - baseline
	}
	relativePass := actual != nil && *actual <= ratioLimit
	practicalPass := deltaLimit > 0 && excess <= maxExcess
	evidence := &EfficiencyGateEvidence{
		Pairs: pairs, Candidate: candidate, Baseline: baseline, Ratio: actual,
		MaxRatio: ratioLimit, Excess: excess, MaxExcess: maxExcess,
		ExcessBasis: basis, RelativePass: relativePass, PracticalPass: practicalPass,
	}
	if !applicable {
		return GateResult{Key: key, Applicable: false, Passed: true, Actual: "n/a", Limit: efficiencyLimitText(ratioLimit, deltaLimit, perPair), Efficiency: evidence}
	}
	ratioText := "unbounded"
	if actual != nil {
		ratioText = strconv.FormatFloat(*actual, 'f', 6, 64)
	}
	return GateResult{
		Key: key, Applicable: true, Passed: relativePass || practicalPass,
		Actual: fmt.Sprintf("ratio=%s,excess=%d", ratioText, excess),
		Limit:  efficiencyLimitText(ratioLimit, deltaLimit, perPair), Efficiency: evidence,
	}
}

func efficiencyLimitText(ratioLimit float64, deltaLimit int64, perPair bool) string {
	text := "ratio<=" + strconv.FormatFloat(ratioLimit, 'f', 6, 64)
	if deltaLimit == 0 {
		return text
	}
	suffix := ""
	if perPair {
		suffix = "/pair"
	}
	return fmt.Sprintf("%s or excess<=%d%s", text, deltaLimit, suffix)
}
