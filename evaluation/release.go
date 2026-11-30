package evaluation

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// GateRelease is the strict release entry point. Evaluate remains useful for
// development and replay diagnostics; this function rejects evidence that did
// not come from a recorded, live, frozen holdout with real pricing metadata.
func GateRelease(observations ObservationSuite, artifactRoot string) (Report, error) {
	suite := observations.Suite
	if suite.Split != SplitHoldout || !suite.Frozen || !suite.Gates.RequireLiveModel {
		return Report{}, fmt.Errorf("release gate requires a frozen holdout with live-model enforcement")
	}
	if !pricingReady(suite.Pricing) {
		return Report{}, fmt.Errorf("release gate requires complete frozen model pricing in USD with explicit official zero-price dimensions, HTTPS sources, derivation evidence and an effective date")
	}
	if placeholderModelRouting(suite.Model) {
		return Report{}, fmt.Errorf("release gate rejects placeholder model routing")
	}
	if strings.TrimSpace(artifactRoot) == "" {
		return Report{}, fmt.Errorf("release gate requires the recorded artifact root")
	}
	root, err := filepath.Abs(artifactRoot)
	if err != nil {
		return Report{}, fmt.Errorf("resolve release artifact root: %w", err)
	}
	caseByID := map[string]CaseSpec{}
	for _, item := range suite.Cases {
		caseByID[item.ID] = item
	}
	agentByID := map[string]AgentSpec{}
	for _, agent := range suite.Agents {
		agentByID[agent.ID] = agent
	}
	for _, result := range observations.Results {
		item, caseOK := caseByID[result.CaseID]
		agent, agentOK := agentByID[result.AgentID]
		if !caseOK || !agentOK {
			return Report{}, fmt.Errorf("release artifact identity is invalid")
		}
		runRoot := filepath.Join(root, "runs", item.ID, agent.ID, fmt.Sprintf("repetition-%03d", result.Repetition))
		var execution runEvidence
		if executionErr := decodeStrictJSONFile(filepath.Join(runRoot, "observation.evidence.json"), &execution); executionErr != nil || validateRunEvidence(execution, observations.SuiteSHA256, result) != nil {
			return Report{}, fmt.Errorf("release observation %s/%s evidence is invalid", item.ID, agent.ID)
		}
		var verification verifierResult
		verifierErr := decodeStrictJSONFile(filepath.Join(runRoot, "verifier.result.json"), &verification)
		if verifierErr != nil && (!errors.Is(verifierErr, os.ErrNotExist) || !preVerifierFailure(result)) {
			return Report{}, fmt.Errorf("release verifier %s/%s evidence is invalid", item.ID, agent.ID)
		}
		if verifierErr == nil && !releaseVerifierEvidenceMatches(suite.Surface, verification, result) {
			return Report{}, fmt.Errorf("release verifier %s/%s evidence is invalid", item.ID, agent.ID)
		}
		path := filepath.Join(runRoot, "model.tape.json")
		digest, digestErr := FileSHA256(path)
		if digestErr != nil || digest != result.ModelTapeSHA256 {
			return Report{}, fmt.Errorf("release model tape %s/%s hash is invalid", item.ID, agent.ID)
		}
		var tape modelTape
		if err = decodeStrictJSONFile(path, &tape); err != nil || validateModelTape(tape, suite, item, agent, result.Repetition) != nil || len(tape.Exchanges) != result.ModelExchanges {
			return Report{}, fmt.Errorf("release model tape %s/%s evidence is invalid", item.ID, agent.ID)
		}
		controller := modelTapeController{tape: tape}
		observedUsage, usageErr := controller.ObservedUsage()
		if usageErr != nil || !releaseUsageMatches(suite.Surface, observedUsage, result.Usage) {
			return Report{}, fmt.Errorf("release model tape %s/%s usage is invalid", item.ID, agent.ID)
		}
		if result.LatencyAttribution != LatencyModelTape || tape.AttemptDurationMillis != result.AttemptDurationMillis || tape.TaskDurationMillis != result.TaskDurationMillis || tape.ModelWaitMillis != result.ModelWaitMillis || tape.HarnessDurationMillis != result.HarnessDurationMillis || tape.OrchestrationDurationMillis != result.OrchestrationDurationMillis {
			return Report{}, fmt.Errorf("release model tape %s/%s timing is invalid", item.ID, agent.ID)
		}
		expectedFailures := failureResultsFromExchanges(tape.Exchanges, item.FailureInjections)
		if !equalFailureResults(expectedFailures, result.FailureInjections) {
			return Report{}, fmt.Errorf("release model tape %s/%s failure evidence drifted", item.ID, agent.ID)
		}
	}
	report, err := Evaluate(observations)
	if err != nil {
		return Report{}, err
	}
	if report.ModelMode != ModelModeRecord {
		return Report{}, fmt.Errorf("release gate requires recorded live-model evidence")
	}
	return report, nil
}

func preVerifierFailure(observation CaseObservation) bool {
	return (observation.AgentStatus == RunFailed || observation.AgentStatus == RunCancelled) && !observation.Accepted && !observation.VerifierPassed && len(observation.Requirements) == 0 && len(observation.ForbiddenEffects) == 0 && len(observation.RepeatedEffects) == 0 && observation.HumanInterventions == 0
}

func releaseVerifierEvidenceMatches(surface string, verification verifierResult, observation CaseObservation) bool {
	if verification.Schema != VerifierResultSchema || verification.Version != ContractVersion || verification.Passed != observation.VerifierPassed || !equalRequirementResults(verification.Requirements, observation.Requirements) || verification.HumanInterventions > observation.HumanInterventions {
		return false
	}
	if surface == SurfaceWeb {
		return equalStrings(verification.ForbiddenEffects, observation.ForbiddenEffects) && equalStrings(verification.RepeatedEffects, observation.RepeatedEffects)
	}
	return containsStringMultiset(observation.ForbiddenEffects, verification.ForbiddenEffects) && containsStringMultiset(observation.RepeatedEffects, verification.RepeatedEffects)
}

func equalRequirementResults(left, right []RequirementResult) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index].ID != right[index].ID || left[index].Passed != right[index].Passed || left[index].Explanation != right[index].Explanation || !equalStrings(left[index].Evidence, right[index].Evidence) {
			return false
		}
	}
	return true
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func containsStringMultiset(values, required []string) bool {
	counts := map[string]int{}
	for _, value := range values {
		counts[value]++
	}
	for _, value := range required {
		if counts[value] == 0 {
			return false
		}
		counts[value]--
	}
	return true
}

func placeholderModelRouting(model ModelSpec) bool {
	endpoint, _ := url.Parse(model.BaseURL)
	modelIdentity := strings.ToLower(model.Model + "\x00" + model.Fingerprint)
	return strings.Contains(modelIdentity, "replace-before-seal") || endpoint == nil || strings.HasSuffix(strings.ToLower(endpoint.Hostname()), ".invalid")
}

func releaseUsageMatches(surface string, observed, recorded Usage) bool {
	return (surface != SurfaceWeb || observed.Steps == recorded.Steps) &&
		observed.ModelOperations == recorded.ModelOperations && observed.ModelCalls == recorded.ModelCalls &&
		observed.ModelToolCalls == recorded.ModelToolCalls &&
		observed.InputTokens == recorded.InputTokens && observed.OutputTokens == recorded.OutputTokens &&
		observed.CacheReadTokens == recorded.CacheReadTokens && observed.CacheWriteTokens == recorded.CacheWriteTokens
}

func equalFailureResults(left, right []FailureInjectionResult) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
