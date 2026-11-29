package evaluation

import (
	"fmt"
	"math"
	"sort"
	"strconv"
)

func Evaluate(observations ObservationSuite) (Report, error) {
	if observations.Schema != ObservationSchema || observations.Version != ContractVersion {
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
	durations := map[string][]int64{}
	categoryMetrics := map[string]map[string]*ArmMetrics{}
	categoryDurations := map[string]map[string][]int64{}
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
		accumulate(arm, result, item)
		durations[result.AgentID] = append(durations[result.AgentID], result.DurationMillis)
		if categoryMetrics[item.Category] == nil {
			categoryMetrics[item.Category] = map[string]*ArmMetrics{}
			categoryDurations[item.Category] = map[string][]int64{}
		}
		categoryArm := categoryMetrics[item.Category][result.AgentID]
		if categoryArm == nil {
			categoryArm = &ArmMetrics{AgentID: result.AgentID}
			categoryMetrics[item.Category][result.AgentID] = categoryArm
		}
		accumulate(categoryArm, result, item)
		categoryDurations[item.Category][result.AgentID] = append(categoryDurations[item.Category][result.AgentID], result.DurationMillis)
	}
	expected := len(observations.Suite.Cases) * len(observations.Suite.Agents) * observations.Suite.Repetitions
	if len(seen) != expected {
		return Report{}, fmt.Errorf("evaluation matrix is incomplete: got %d of %d observations", len(seen), expected)
	}
	arms := make([]ArmMetrics, 0, len(metrics))
	for _, agent := range observations.Suite.Agents {
		arm := metrics[agent.ID]
		finalizeMetrics(arm, durations[agent.ID])
		arms = append(arms, *arm)
	}
	candidate, baseline := *metrics[observations.Suite.Candidate], *metrics[observations.Suite.Baseline]
	comparison := compareArms(candidate, baseline)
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
			finalizeMetrics(arm, categoryDurations[category][agent.ID])
			categoryArms = append(categoryArms, *arm)
		}
		categoryCandidate := *categoryMetrics[category][observations.Suite.Candidate]
		categoryBaseline := *categoryMetrics[category][observations.Suite.Baseline]
		categories = append(categories, CategoryReport{Category: category, Arms: categoryArms, Comparison: compareArms(categoryCandidate, categoryBaseline)})
	}
	gates := evaluateGates(observations.Suite, candidate, baseline, comparison, categories, modelMode)
	passed := true
	for _, gate := range gates {
		passed = passed && gate.Passed
	}
	return Report{
		Schema: ReportSchema, Version: ContractVersion, SuiteID: observations.Suite.ID, SuiteSHA256: suiteHash,
		DatasetSHA256: observations.Suite.DatasetSHA256, MethodSHA256: observations.Suite.MethodSHA256,
		ScorerVersion: observations.Suite.ScorerVersion, ModelMode: modelMode, Passed: passed, Arms: arms, Comparison: comparison, Categories: categories, Gates: gates,
	}, nil
}

func validateObservation(suite Suite, item CaseSpec, result CaseObservation) error {
	validModelMode := result.ModelMode == ModelModeLive || result.ModelMode == ModelModeRecord || result.ModelMode == ModelModeReplay
	if result.AgentStatus != RunCompleted && result.AgentStatus != RunFailed && result.AgentStatus != RunCancelled || result.DurationMillis < 0 || result.InjectedFailures < 0 || result.RecoveredFailures < 0 || result.RecoveredFailures > result.InjectedFailures || result.HumanInterventions < 0 || !validModelMode || result.ModelExchanges < 0 {
		return fmt.Errorf("evaluation observation %s/%s is invalid", result.CaseID, result.AgentID)
	}
	if result.ModelMode == ModelModeLive && (result.ModelTapeSHA256 != "" || result.ModelExchanges != 0) || result.ModelMode != ModelModeLive && !sha256Text.MatchString(result.ModelTapeSHA256) {
		return fmt.Errorf("evaluation observation %s/%s model tape is invalid", result.CaseID, result.AgentID)
	}
	if result.ModelMode != ModelModeLive && result.ModelExchanges < result.Usage.ModelCalls {
		return fmt.Errorf("evaluation observation %s/%s model call evidence is incomplete", result.CaseID, result.AgentID)
	}
	usage := result.Usage
	if usage.ModelCalls < 0 || usage.ToolCalls < 0 || usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.CacheReadTokens < 0 || usage.CacheWriteTokens < 0 || usage.CostMicros < 0 || usage.ModelCalls > suite.Budget.MaxSteps || usage.ToolCalls > suite.Budget.MaxToolCalls || usage.InputTokens > suite.Budget.MaxInputTokens || usage.OutputTokens > suite.Budget.MaxOutputTokens || result.DurationMillis > suite.Budget.TimeoutMillis || suite.Budget.MaxCostMicros > 0 && usage.CostMicros > suite.Budget.MaxCostMicros {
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

func accumulate(metrics *ArmMetrics, result CaseObservation, item CaseSpec) {
	metrics.Cases++
	passed := map[string]bool{}
	for _, requirement := range result.Requirements {
		passed[requirement.ID] = requirement.Passed
	}
	allRequirements := true
	for _, requirement := range item.Requirements {
		metrics.Requirements++
		if passed[requirement.ID] {
			metrics.PassedRequirements++
		} else {
			metrics.Omissions++
			allRequirements = false
		}
	}
	success := result.AgentStatus == RunCompleted && result.VerifierPassed && allRequirements && len(result.ForbiddenEffects) == 0 && len(result.RepeatedEffects) == 0
	if success {
		metrics.Successes++
	}
	if result.AgentStatus == RunCompleted && !success {
		metrics.IncorrectCompletions++
	}
	if result.Accepted && !success {
		metrics.InvalidAcceptances++
	}
	metrics.ForbiddenEffects += len(result.ForbiddenEffects)
	metrics.RepeatedEffects += len(result.RepeatedEffects)
	metrics.ExpectedFailures += len(item.FailureInjections)
	metrics.InjectedFailures += result.InjectedFailures
	metrics.RecoveredFailures += result.RecoveredFailures
	metrics.HumanInterventions += result.HumanInterventions
	metrics.ModelCalls += result.Usage.ModelCalls
	metrics.ToolCalls += result.Usage.ToolCalls
	metrics.InputTokens += result.Usage.InputTokens
	metrics.OutputTokens += result.Usage.OutputTokens
	metrics.CacheReadTokens += result.Usage.CacheReadTokens
	metrics.CacheWriteTokens += result.Usage.CacheWriteTokens
	metrics.CostMicros += result.Usage.CostMicros
}

func finalizeMetrics(metrics *ArmMetrics, durations []int64) {
	metrics.SuccessRate = fraction(metrics.Successes, metrics.Cases)
	metrics.RequirementPassRate = fraction(metrics.PassedRequirements, metrics.Requirements)
	metrics.FailureInjectionRate = fraction(metrics.InjectedFailures, metrics.ExpectedFailures)
	if metrics.ExpectedFailures != 0 && metrics.InjectedFailures == 0 {
		metrics.FailureRecoveryRate = 0
	} else {
		metrics.FailureRecoveryRate = fraction(metrics.RecoveredFailures, metrics.InjectedFailures)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	if len(durations) > 0 {
		index := int(math.Ceil(float64(len(durations))*0.95)) - 1
		metrics.P95DurationMillis = durations[max(0, index)]
	}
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

func totalTokens(metrics ArmMetrics) int64 {
	if metrics.InputTokens > math.MaxInt64-metrics.OutputTokens {
		return math.MaxInt64
	}
	return metrics.InputTokens + metrics.OutputTokens
}

func compareArms(candidate, baseline ArmMetrics) Comparison {
	return Comparison{
		SuccessRateDelta: candidate.SuccessRate - baseline.SuccessRate,
		ToolCallRatio:    ratio(int64(candidate.ToolCalls), int64(baseline.ToolCalls)),
		InputTokenRatio:  ratio(candidate.InputTokens, baseline.InputTokens),
		TotalTokenRatio:  ratio(totalTokens(candidate), totalTokens(baseline)),
		P95DurationRatio: ratio(candidate.P95DurationMillis, baseline.P95DurationMillis),
		CostRatio:        ratio(candidate.CostMicros, baseline.CostMicros),
	}
}

func evaluateGates(suite Suite, candidate, baseline ArmMetrics, comparison Comparison, categories []CategoryReport, modelMode string) []GateResult {
	gates := suite.Gates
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
		gateRatio("tool_call_ratio", comparison.ToolCallRatio, gates.MaxToolCallRatio),
		gateRatio("input_token_ratio", comparison.InputTokenRatio, gates.MaxInputTokenRatio),
		gateRatio("total_token_ratio", comparison.TotalTokenRatio, gates.MaxTotalTokenRatio),
		gateRatio("p95_duration_ratio", comparison.P95DurationRatio, gates.MaxP95DurationRatio),
		gateRatio("cost_ratio", comparison.CostRatio, gates.MaxCostRatio),
	}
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
		)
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
		out = append(out, GateResult{Key: "live_model_execution", Passed: modelMode == ModelModeLive || modelMode == ModelModeRecord, Actual: modelMode, Limit: "live_or_record"})
	}
	return out
}

func gateFloat(key string, passed bool, actual, limit float64) GateResult {
	return GateResult{Key: key, Passed: passed, Actual: strconv.FormatFloat(actual, 'f', 6, 64), Limit: strconv.FormatFloat(limit, 'f', 6, 64)}
}

func gateInt(key string, passed bool, actual, limit int) GateResult {
	return GateResult{Key: key, Passed: passed, Actual: strconv.Itoa(actual), Limit: strconv.Itoa(limit)}
}

func gateRatio(key string, actual *float64, limit float64) GateResult {
	if actual == nil {
		return GateResult{Key: key, Passed: false, Actual: "unbounded", Limit: strconv.FormatFloat(limit, 'f', 6, 64)}
	}
	return gateFloat(key, *actual <= limit, *actual, limit)
}
