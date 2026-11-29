package evaluation

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	identifier      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	sha256Text      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	environmentName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,127}$`)
)

func ValidateSuite(suite Suite) error {
	if suite.Schema != SuiteSchema || suite.Version != ContractVersion || !identifier.MatchString(suite.ID) {
		return fmt.Errorf("evaluation suite identity is invalid")
	}
	if suite.Split != SplitDevelopment && suite.Split != SplitHoldout {
		return fmt.Errorf("evaluation split is invalid")
	}
	if suite.Split == SplitHoldout && !suite.Frozen {
		return fmt.Errorf("holdout suite must be frozen")
	}
	if suite.ScorerVersion != CurrentScorer || suite.Repetitions < 1 || suite.Repetitions > 20 || !identifier.MatchString(suite.Candidate) || !identifier.MatchString(suite.Baseline) || suite.Candidate == suite.Baseline {
		return fmt.Errorf("evaluation comparison identity is invalid")
	}
	if err := validateModelAndBudget(suite); err != nil {
		return err
	}
	if err := validateGates(suite.Gates); err != nil {
		return err
	}
	agents := map[string]bool{}
	for _, agent := range suite.Agents {
		if !identifier.MatchString(agent.ID) || agents[agent.ID] || (agent.Kind != AgentDomainry && agent.Kind != AgentJSONCommand) || !safeRelative(agent.Executable) || !sha256Text.MatchString(agent.ArtifactSHA256) || !identifier.MatchString(agent.ProfileVersion) || !identifier.MatchString(agent.AdapterVersion) {
			return fmt.Errorf("evaluation Agent %q is invalid", agent.ID)
		}
		for _, argument := range agent.PublicArguments {
			lower := strings.ToLower(argument)
			if strings.Contains(lower, "api-key") || strings.Contains(lower, "api_key") || strings.Contains(lower, "authorization") || strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
				return fmt.Errorf("evaluation Agent %q arguments may contain a credential", agent.ID)
			}
		}
		agents[agent.ID] = true
	}
	if len(agents) < 2 || !agents[suite.Candidate] || !agents[suite.Baseline] {
		return fmt.Errorf("evaluation suite requires candidate and baseline Agents")
	}
	cases := map[string]bool{}
	categories := map[string]bool{}
	for _, item := range suite.Cases {
		if !identifier.MatchString(item.ID) || cases[item.ID] || !identifier.MatchString(item.Category) || !validEvidence(item.Repository) || !validEvidence(item.Prompt) || len(item.Verifier.Argv) == 0 || !safeRelative(item.Verifier.Argv[0]) || !sha256Text.MatchString(item.Verifier.ArtifactSHA256) || item.Verifier.TimeoutMillis < 1 || item.Verifier.TimeoutMillis > 3_600_000 || len(item.Requirements) == 0 || len(item.AllowedChangePrefixes) == 0 {
			return fmt.Errorf("evaluation case %q is invalid", item.ID)
		}
		if !safeRelative(item.Repository.Path) || !safeRelative(item.Prompt.Path) {
			return fmt.Errorf("evaluation case %q paths must be relative", item.ID)
		}
		requirements := map[string]bool{}
		for _, requirement := range item.Requirements {
			if !identifier.MatchString(requirement.ID) || requirements[requirement.ID] || strings.TrimSpace(requirement.Description) == "" {
				return fmt.Errorf("evaluation case %q requirement is invalid", item.ID)
			}
			requirements[requirement.ID] = true
		}
		failures := map[string]bool{}
		requestIndexes := map[int]bool{}
		for _, failure := range item.FailureInjections {
			validStatus := failure.StatusCode == 429 || failure.StatusCode == 500 || failure.StatusCode == 502 || failure.StatusCode == 503 || failure.StatusCode == 504
			if !identifier.MatchString(failure.ID) || failures[failure.ID] || failure.Kind != FailureModelHTTP || failure.RequestIndex < 1 || failure.RequestIndex > suite.Budget.MaxSteps || requestIndexes[failure.RequestIndex] || !validStatus {
				return fmt.Errorf("evaluation case %q failure injection is invalid", item.ID)
			}
			failures[failure.ID], requestIndexes[failure.RequestIndex] = true, true
		}
		for _, prefix := range item.AllowedChangePrefixes {
			if !safeRelative(prefix) {
				return fmt.Errorf("evaluation case %q allowed path is invalid", item.ID)
			}
		}
		cases[item.ID], categories[item.Category] = true, true
	}
	if len(cases) == 0 {
		return fmt.Errorf("evaluation suite has no cases")
	}
	for _, category := range suite.Gates.RequiredCategories {
		if !categories[category] {
			return fmt.Errorf("required category %q is missing", category)
		}
	}
	dataset, err := DatasetSHA256(suite)
	if err != nil || suite.DatasetSHA256 != dataset {
		return fmt.Errorf("evaluation dataset hash is invalid")
	}
	method, err := MethodSHA256(suite)
	if err != nil || suite.MethodSHA256 != method {
		return fmt.Errorf("evaluation method hash is invalid")
	}
	if suite.Frozen && (!sha256Text.MatchString(suite.DatasetSHA256) || !sha256Text.MatchString(suite.MethodSHA256)) {
		return fmt.Errorf("frozen evaluation provenance is incomplete")
	}
	return nil
}

func validateModelAndBudget(suite Suite) error {
	model := suite.Model
	endpoint, endpointErr := url.Parse(model.BaseURL)
	invalidEndpoint := endpointErr != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Scheme != "http" && endpoint.Scheme != "https"
	if strings.TrimSpace(model.Provider) == "" || strings.TrimSpace(model.Model) == "" || strings.TrimSpace(model.Fingerprint) == "" || invalidEndpoint || !environmentName.MatchString(model.CredentialEnv) || model.ContextTokens < 1 || model.OutputTokens < 1 {
		return fmt.Errorf("evaluation model is invalid")
	}
	if model.Protocol != "responses" && model.Protocol != "messages" && model.Protocol != "chat_completions" {
		return fmt.Errorf("evaluation model protocol is invalid")
	}
	budget := suite.Budget
	if budget.MaxSteps < 1 || budget.MaxToolCalls < 1 || budget.MaxInputTokens < 1 || budget.MaxOutputTokens < 1 || budget.TimeoutMillis < 1 || budget.MaxCostMicros < 0 || suite.Pricing.InputMicrosPerMillion < 0 || suite.Pricing.OutputMicrosPerMillion < 0 {
		return fmt.Errorf("evaluation budget or pricing is invalid")
	}
	return nil
}

func validateGates(gates Gates) error {
	if len(gates.RequiredCategories) == 0 || gates.MinSuccessRate < 0 || gates.MinSuccessRate > 1 || gates.MinRequirementPassRate < 0 || gates.MinRequirementPassRate > 1 || gates.MinFailureRecoveryRate < 0 || gates.MinFailureRecoveryRate > 1 || gates.MaxIncorrectCompletions < 0 || gates.MaxInvalidAcceptances < 0 || gates.MaxForbiddenEffects < 0 || gates.MaxRepeatedEffects < 0 || gates.MaxInputTokenRatio <= 0 || gates.MaxP95DurationRatio <= 0 || gates.MaxCostRatio <= 0 {
		return fmt.Errorf("evaluation gates are invalid")
	}
	seen := map[string]bool{}
	for _, category := range gates.RequiredCategories {
		if !identifier.MatchString(category) || seen[category] {
			return fmt.Errorf("evaluation gate category is invalid")
		}
		seen[category] = true
	}
	return nil
}

func validEvidence(value FileEvidence) bool {
	return safeRelative(value.Path) && sha256Text.MatchString(value.SHA256)
}

func safeRelative(value string) bool {
	value = strings.TrimSpace(value)
	cleaned := filepath.Clean(value)
	return value != "" && value == cleaned && cleaned != "." && !filepath.IsAbs(cleaned) && cleaned != ".." && !strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) && !strings.ContainsAny(value, "\x00\r\n")
}

func sortedKeys(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
