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
	comparison := Comparison{
		SuccessRateDelta: candidate.SuccessRate - baseline.SuccessRate,
		ToolCallRatio:    ratio(int64(candidate.ToolCalls), int64(baseline.ToolCalls)),
		InputTokenRatio:  ratio(candidate.InputTokens, baseline.InputTokens),
		TotalTokenRatio:  ratio(totalTokens(candidate), totalTokens(baseline)),
		P95DurationRatio: ratio(candidate.P95DurationMillis, baseline.P95DurationMillis),
		CostRatio:        ratio(candidate.CostMicros, baseline.CostMicros),
	}
	gates := evaluateGates(observations.Suite, candidate, baseline, comparison, modelMode)
	passed := true
	for _, gate := range gates {
		passed = passed && gate.Passed
	}
	return Report{
		Schema: ReportSchema, Version: ContractVersion, SuiteID: observations.Suite.ID, SuiteSHA256: suiteHash,
		DatasetSHA256: observations.Suite.DatasetSHA256, MethodSHA256: observations.Suite.MethodSHA256,
		ScorerVersion: observations.Suite.ScorerVersion, ModelMode: modelMode, Passed: passed, Arms: arms, Comparison: comparison, Gates: gates,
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
	expectedCost := tokenCost(usage.InputTokens, usage.OutputTokens, suite.Pricing)
	if usage.CostMicros != expectedCost {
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

func tokenCost(input, output int64, pricing Pricing) int64 {
	return ceilMillion(input*pricing.InputMicrosPerMillion) + ceilMillion(output*pricing.OutputMicrosPerMillion)
}

func ceilMillion(value int64) int64 {
	if value == 0 {
		return 0
	}
	return (value + 999_999) / 1_000_000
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
	metrics.FailureRecoveryRate = fraction(metrics.RecoveredFailures, metrics.InjectedFailures)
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

func evaluateGates(suite Suite, candidate, baseline ArmMetrics, comparison Comparison, modelMode string) []GateResult {
	gates := suite.Gates
	out := []GateResult{
		gateFloat("success_rate", candidate.SuccessRate >= gates.MinSuccessRate, candidate.SuccessRate, gates.MinSuccessRate),
		gateFloat("requirement_pass_rate", candidate.RequirementPassRate >= gates.MinRequirementPassRate, candidate.RequirementPassRate, gates.MinRequirementPassRate),
		gateFloat("failure_recovery_rate", candidate.InjectedFailures == 0 || candidate.FailureRecoveryRate >= gates.MinFailureRecoveryRate, candidate.FailureRecoveryRate, gates.MinFailureRecoveryRate),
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
