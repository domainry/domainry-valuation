package evaluation

import (
	"fmt"
	"net/url"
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
	if suite.Pricing.InputMicrosPerMillion <= 0 || suite.Pricing.CacheReadMicrosPerMillion <= 0 || suite.Pricing.CacheWriteMicrosPerMillion <= 0 || suite.Pricing.OutputMicrosPerMillion <= 0 {
		return Report{}, fmt.Errorf("release gate requires positive frozen model pricing")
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
		path := filepath.Join(root, "runs", item.ID, agent.ID, fmt.Sprintf("repetition-%03d", result.Repetition), "model.tape.json")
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

func placeholderModelRouting(model ModelSpec) bool {
	endpoint, _ := url.Parse(model.BaseURL)
	modelIdentity := strings.ToLower(model.Model + "\x00" + model.Fingerprint)
	return strings.Contains(modelIdentity, "replace-before-seal") || endpoint == nil || strings.HasSuffix(strings.ToLower(endpoint.Hostname()), ".invalid")
}

func releaseUsageMatches(surface string, observed, recorded Usage) bool {
	return observed.ModelCalls == recorded.ModelCalls &&
		(surface != SurfaceWeb || observed.ToolCalls == recorded.ToolCalls) &&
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
