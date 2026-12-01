package evaluation

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	identifier      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	sha256Text      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	environmentName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,127}$`)
	webPlaceholder  = regexp.MustCompile(`\$\{([a-z][a-z0-9_.-]{0,127})\}`)
	webJSONPath     = regexp.MustCompile(`^[a-zA-Z0-9_-]+(?:\.[a-zA-Z0-9_-]+)*$`)
	webHeaderName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,126}$`)
)

func ValidateSuite(suite Suite) error {
	if suite.Schema != SuiteSchema || suite.Version != SuiteContractVersion || !identifier.MatchString(suite.ID) {
		return fmt.Errorf("evaluation suite identity is invalid")
	}
	if suite.Split != SplitDevelopment && suite.Split != SplitHoldout {
		return fmt.Errorf("evaluation split is invalid")
	}
	if suite.Split == SplitHoldout && !suite.Frozen {
		return fmt.Errorf("holdout suite must be frozen")
	}
	if suite.ScorerVersion != currentScorer(suite.Surface) || suite.ExecutionSchedule != ScheduleCounterbalancedRotation || (suite.Surface != SurfaceWorkspace && suite.Surface != SurfaceWeb) || suite.Repetitions < 1 || suite.Repetitions > 20 || !identifier.MatchString(suite.Candidate) || !identifier.MatchString(suite.Baseline) || suite.Candidate == suite.Baseline {
		return fmt.Errorf("evaluation comparison identity is invalid")
	}
	if err := validateSurface(suite); err != nil {
		return err
	}
	if err := validateModelAndBudget(suite); err != nil {
		return err
	}
	if err := validateGates(suite.Gates); err != nil {
		return err
	}
	agents := map[string]bool{}
	for _, agent := range suite.Agents {
		validKind := suite.Surface == SurfaceWorkspace && (agent.Kind == AgentDomainry || agent.Kind == AgentJSONCommand) || suite.Surface == SurfaceWeb && agent.Kind == AgentWeb
		if !identifier.MatchString(agent.ID) || agents[agent.ID] || !validKind || !safeRelative(agent.Executable) || !sha256Text.MatchString(agent.ArtifactSHA256) || !identifier.MatchString(agent.ProfileVersion) || !identifier.MatchString(agent.AdapterVersion) {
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
	if len(agents) != 2 || !agents[suite.Candidate] || !agents[suite.Baseline] {
		return fmt.Errorf("evaluation suite requires exactly one candidate and one baseline Agent")
	}
	cases := map[string]bool{}
	categories := map[string]bool{}
	for _, item := range suite.Cases {
		validCaseShape := suite.Surface == SurfaceWorkspace && len(item.AllowedChangePrefixes) > 0 && len(item.WebInputs) == 0 && item.WebExpectation == nil && len(item.WebCapabilityChecks) == 0 && len(item.WebSteps) == 0 && item.WebObservation == nil || suite.Surface == SurfaceWeb && len(item.AllowedChangePrefixes) == 0 && len(item.WebInputs) <= 8 && item.WebExpectation != nil && validEvidence(*item.WebExpectation) && len(item.WebSteps) > 0 && item.WebObservation != nil
		if !identifier.MatchString(item.ID) || cases[item.ID] || !identifier.MatchString(item.Category) || !validEvidence(item.Repository) || !validEvidence(item.Prompt) || len(item.Verifier.Argv) == 0 || !safeRelative(item.Verifier.Argv[0]) || !sha256Text.MatchString(item.Verifier.ArtifactSHA256) || item.Verifier.TimeoutMillis < 1 || item.Verifier.TimeoutMillis > 3_600_000 || len(item.Requirements) == 0 || !validCaseShape {
			return fmt.Errorf("evaluation case %q is invalid", item.ID)
		}
		if !safeRelative(item.Repository.Path) || !safeRelative(item.Prompt.Path) || item.WebExpectation != nil && !safeRelative(item.WebExpectation.Path) {
			return fmt.Errorf("evaluation case %q paths must be relative", item.ID)
		}
		for name, input := range item.WebInputs {
			if !identifier.MatchString(name) || !validEvidence(input) || !safeRelative(input.Path) {
				return fmt.Errorf("evaluation case %q Web input %q is invalid", item.ID, name)
			}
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
			if !identifier.MatchString(failure.ID) || failures[failure.ID] || failure.Kind != FailureModelHTTP || failure.RequestIndex < 1 || failure.RequestIndex > suite.Budget.MaxModelCalls || requestIndexes[failure.RequestIndex] || !validStatus {
				return fmt.Errorf("evaluation case %q failure injection is invalid", item.ID)
			}
			failures[failure.ID], requestIndexes[failure.RequestIndex] = true, true
		}
		for _, prefix := range item.AllowedChangePrefixes {
			if !safeRelative(prefix) {
				return fmt.Errorf("evaluation case %q allowed path is invalid", item.ID)
			}
		}
		if suite.Surface == SurfaceWeb {
			if err := validateWebCase(item, suite); err != nil {
				return err
			}
		}
		cases[item.ID], categories[item.Category] = true, true
	}
	if len(cases) == 0 {
		return fmt.Errorf("evaluation suite has no cases")
	}
	if len(cases)*suite.Repetitions*len(agents) > MaximumRunAttempts {
		return fmt.Errorf("evaluation suite exceeds the bounded attempt limit")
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

func currentScorer(surface string) string {
	if surface == SurfaceWeb {
		return CurrentWebScorer
	}
	return CurrentScorer
}

func validateSurface(suite Suite) error {
	if suite.Surface == SurfaceWorkspace {
		if suite.Web != nil {
			return fmt.Errorf("workspace evaluation cannot declare a web process")
		}
		return nil
	}
	if suite.Web == nil {
		return fmt.Errorf("web evaluation process is required")
	}
	web := *suite.Web
	if web.StartupTimeoutMillis < 1 || web.StartupTimeoutMillis > 300_000 || !validWebRoute(web.ReadinessPath) || len(web.CapabilityChecks) == 0 || len(web.CapabilityChecks) > 16 {
		return fmt.Errorf("web evaluation startup contract is invalid")
	}
	capabilityIDs := map[string]bool{}
	if err := validateWebCapabilityChecks(web.CapabilityChecks, capabilityIDs); err != nil {
		return err
	}
	login := web.Login
	if login.Method != "POST" || !validWebRoute(login.Path) || !safeEvaluationEnvironmentName(login.LoginIDEnv) || !safeEvaluationEnvironmentName(login.PasswordEnv) || login.LoginIDEnv == login.PasswordEnv || login.LoginIDEnv == suite.Model.CredentialEnv || login.PasswordEnv == suite.Model.CredentialEnv || !webJSONPath.MatchString(login.LoginIDField) || !webJSONPath.MatchString(login.PasswordField) || login.LoginIDField == login.PasswordField {
		return fmt.Errorf("web evaluation login contract is invalid")
	}
	if (login.TokenPath == "") != (login.TokenHeader == "") || login.TokenPath != "" && (!webJSONPath.MatchString(login.TokenPath) || !validWebProjectionHeader(login.TokenHeader, true)) || (login.WorkspacePath == "") != (login.WorkspaceHeader == "") || login.WorkspacePath != "" && (!webJSONPath.MatchString(login.WorkspacePath) || !validWebProjectionHeader(login.WorkspaceHeader, false)) || login.TokenHeader != "" && strings.EqualFold(login.TokenHeader, login.WorkspaceHeader) || len(login.TokenPrefix) > 256 || strings.ContainsAny(login.TokenPrefix, "\x00\r\n") {
		return fmt.Errorf("web evaluation login projection is invalid")
	}
	modelNames := []string{web.ModelEnvironment.Provider, web.ModelEnvironment.Protocol, web.ModelEnvironment.Model, web.ModelEnvironment.BaseURL, web.ModelEnvironment.Credential}
	optionalNames := []string{web.ModelEnvironment.Fingerprint, web.ModelEnvironment.Reasoning, web.ModelEnvironment.ContextTokens, web.ModelEnvironment.OutputTokens}
	executionNames := []string{web.ExecutionEnvironment.MaxSteps, web.ExecutionEnvironment.MaxToolCalls, web.ExecutionEnvironment.TimeoutMillis}
	seen := map[string]bool{}
	seen[login.LoginIDEnv], seen[login.PasswordEnv] = true, true
	for _, name := range modelNames {
		if !safeEvaluationEnvironmentName(name) || seen[name] {
			return fmt.Errorf("web evaluation model environment is invalid")
		}
		seen[name] = true
	}
	for _, name := range optionalNames {
		if name == "" {
			continue
		}
		if !safeEvaluationEnvironmentName(name) || seen[name] {
			return fmt.Errorf("web evaluation model environment is invalid")
		}
		seen[name] = true
	}
	for _, name := range executionNames {
		if !safeEvaluationEnvironmentName(name) || seen[name] {
			return fmt.Errorf("web evaluation execution environment is invalid")
		}
		seen[name] = true
	}
	allowed := map[string]bool{
		"address": true, "host": true, "port": true, "base_url": true, "run_root": true, "secret_root": true, "workspace": true, "database_path": true,
		"model_provider": true, "model_protocol": true, "model": true, "model_fingerprint": true, "model_base_url": true,
		"model_credential": true, "reasoning_effort": true, "context_tokens": true, "output_tokens": true,
		"default_login_id": true, "default_login_password": true, "login_id": true, "login_password": true,
	}
	for name, value := range web.Environment {
		if !safeEvaluationEnvironmentName(name) || seen[name] || !validWebTemplate(value, allowed) {
			return fmt.Errorf("web evaluation environment %q is invalid", name)
		}
		lower := strings.ToLower(name)
		credentialName := strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "api_key") || strings.Contains(lower, "apikey")
		if credentialName && value != "${model_credential}" && value != "${login_password}" && value != "${default_login_password}" && value != "${secret_root}" {
			return fmt.Errorf("web evaluation environment %q may contain a credential", name)
		}
	}
	return nil
}

func validateWebCapabilityChecks(checks []WebCapabilityCheck, capabilityIDs map[string]bool) error {
	for _, check := range checks {
		if !identifier.MatchString(check.ID) || capabilityIDs[check.ID] || !validWebRoute(check.Path) || len(check.ExpectedStatus) == 0 || len(check.Assertions) == 0 || len(check.Assertions) > 32 {
			return fmt.Errorf("web evaluation capability check %q is invalid", check.ID)
		}
		capabilityIDs[check.ID] = true
		statuses := map[int]bool{}
		for _, status := range check.ExpectedStatus {
			if status < 100 || status > 599 || statuses[status] {
				return fmt.Errorf("web evaluation capability check %q status is invalid", check.ID)
			}
			statuses[status] = true
		}
		for _, assertion := range check.Assertions {
			if !validWebCapabilityAssertion(assertion) {
				return fmt.Errorf("web evaluation capability check %q assertion is invalid", check.ID)
			}
		}
	}
	return nil
}

func validWebCapabilityAssertion(assertion WebCapabilityAssertion) bool {
	if !webJSONPath.MatchString(assertion.Path) {
		return false
	}
	switch assertion.Operator {
	case WebCapabilityNonempty:
		return assertion.Value == "" && len(assertion.Match) == 0
	case WebCapabilityEquals:
		return validWebCapabilityValue(assertion.Value) && len(assertion.Match) == 0
	case WebCapabilityContainsObject:
		if assertion.Value != "" || len(assertion.Match) == 0 || len(assertion.Match) > 16 {
			return false
		}
		for path, value := range assertion.Match {
			if !webJSONPath.MatchString(path) || !validWebCapabilityValue(value) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func validWebCapabilityValue(value string) bool {
	return value != "" && len(value) <= 256 && !strings.ContainsAny(value, "\x00\r\n")
}

func validateWebCase(item CaseSpec, suite Suite) error {
	if len(suite.Web.CapabilityChecks)+len(item.WebCapabilityChecks) > 16 {
		return fmt.Errorf("evaluation case %q capability checks exceed the limit", item.ID)
	}
	capabilityIDs := make(map[string]bool, len(suite.Web.CapabilityChecks)+len(item.WebCapabilityChecks))
	for _, check := range suite.Web.CapabilityChecks {
		capabilityIDs[check.ID] = true
	}
	if err := validateWebCapabilityChecks(item.WebCapabilityChecks, capabilityIDs); err != nil {
		return fmt.Errorf("evaluation case %q: %w", item.ID, err)
	}
	if item.WebPrincipal != nil {
		principal := item.WebPrincipal
		if !safeEvaluationEnvironmentName(principal.LoginIDEnv) || !safeEvaluationEnvironmentName(principal.PasswordEnv) || principal.LoginIDEnv == principal.PasswordEnv || principal.LoginIDEnv == suite.Model.CredentialEnv || principal.PasswordEnv == suite.Model.CredentialEnv {
			return fmt.Errorf("evaluation case %q web principal is invalid", item.ID)
		}
	}
	reservedEnvironment := map[string]bool{
		suite.Web.Login.LoginIDEnv: true, suite.Web.Login.PasswordEnv: true,
	}
	for _, name := range []string{
		suite.Web.ModelEnvironment.Provider, suite.Web.ModelEnvironment.Protocol, suite.Web.ModelEnvironment.Model,
		suite.Web.ModelEnvironment.Fingerprint, suite.Web.ModelEnvironment.BaseURL, suite.Web.ModelEnvironment.Credential,
		suite.Web.ModelEnvironment.Reasoning, suite.Web.ModelEnvironment.ContextTokens, suite.Web.ModelEnvironment.OutputTokens,
		suite.Web.ExecutionEnvironment.MaxSteps, suite.Web.ExecutionEnvironment.MaxToolCalls, suite.Web.ExecutionEnvironment.TimeoutMillis,
	} {
		if name != "" {
			reservedEnvironment[name] = true
		}
	}
	for name := range suite.Web.Environment {
		reservedEnvironment[name] = true
	}
	if item.WebPrincipal != nil {
		reservedEnvironment[item.WebPrincipal.LoginIDEnv] = true
		reservedEnvironment[item.WebPrincipal.PasswordEnv] = true
	}
	caseEnvironmentPlaceholders := map[string]bool{
		"address": true, "host": true, "port": true, "base_url": true, "run_root": true, "secret_root": true, "workspace": true, "database_path": true,
		"model_provider": true, "model_protocol": true, "model": true, "model_fingerprint": true, "model_base_url": true,
		"model_credential": true, "reasoning_effort": true, "context_tokens": true, "output_tokens": true,
		"default_login_id": true, "default_login_password": true, "login_id": true, "login_password": true,
	}
	for name, value := range item.WebEnvironment {
		if !safeEvaluationEnvironmentName(name) || reservedEnvironment[name] || !validWebTemplate(value, caseEnvironmentPlaceholders) {
			return fmt.Errorf("evaluation case %q web environment %q is invalid", item.ID, name)
		}
		lower := strings.ToLower(name)
		credentialName := strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "api_key") || strings.Contains(lower, "apikey")
		if credentialName && value != "${model_credential}" && value != "${login_password}" && value != "${default_login_password}" && value != "${secret_root}" {
			return fmt.Errorf("evaluation case %q web environment %q may contain a credential", item.ID, name)
		}
		reservedEnvironment[name] = true
	}
	steps := map[string]bool{}
	captureNames := map[string]bool{}
	for _, step := range item.WebSteps {
		placeholders := webCasePlaceholders(captureNames, nil)
		bodyPlaceholders := webCasePlaceholders(captureNames, item.WebInputs)
		if !identifier.MatchString(step.ID) || steps[step.ID] || !validWebMethod(step.Method) || !validWebRoute(step.Path) || !validWebTemplate(step.Path, placeholders) || len(step.ExpectedStatus) == 0 {
			return fmt.Errorf("evaluation case %q web step is invalid", item.ID)
		}
		statuses := map[int]bool{}
		for _, status := range step.ExpectedStatus {
			if status < 100 || status > 599 || statuses[status] {
				return fmt.Errorf("evaluation case %q web step status is invalid", item.ID)
			}
			statuses[status] = true
		}
		for name, value := range step.Headers {
			lower := strings.ToLower(strings.TrimSpace(name))
			if !webHeaderName.MatchString(name) || lower == "authorization" || lower == "proxy-authorization" || lower == "cookie" || lower == "host" || lower == "content-length" || strings.Contains(lower, "token") || strings.Contains(lower, "secret") || !validWebTemplate(value, placeholders) {
				return fmt.Errorf("evaluation case %q web step header is invalid", item.ID)
			}
		}
		if raw, err := json.Marshal(step.Body); err != nil || len(raw) > 1<<20 || !validWebTemplateValue(step.Body, bodyPlaceholders) {
			return fmt.Errorf("evaluation case %q web step body is invalid", item.ID)
		}
		for name, path := range step.Captures {
			if !identifier.MatchString(name) || captureNames[name] || !webJSONPath.MatchString(path) {
				return fmt.Errorf("evaluation case %q web capture is invalid", item.ID)
			}
			captureNames[name] = true
		}
		if step.Poll != nil {
			poll := step.Poll
			validFailures := len(poll.FailureValues) == 0 || validWebScalarSet(poll.FailureValues, poll.Values)
			if step.Method != "GET" || !webJSONPath.MatchString(poll.Path) || !validWebScalarSet(poll.Values, nil) || !validFailures || poll.IntervalMillis < 1 || poll.IntervalMillis > 10_000 || poll.TimeoutMillis < 1 || poll.TimeoutMillis > suite.Budget.TimeoutMillis {
				return fmt.Errorf("evaluation case %q web poll is invalid", item.ID)
			}
		}
		steps[step.ID] = true
	}
	observation := item.WebObservation
	if observation == nil || !steps[observation.StepID] || !webJSONPath.MatchString(observation.StatusPath) || !validWebScalarSet(observation.CompletedValues, nil) || len(observation.CancelledValues) > 0 && !validWebScalarSet(observation.CancelledValues, observation.CompletedValues) {
		return fmt.Errorf("evaluation case %q web observation is invalid", item.ID)
	}
	if !validWebMetricEvidence(observation.ToolCallEvidence, steps) {
		return fmt.Errorf("evaluation case %q Web tool-call evidence is invalid", item.ID)
	}
	if !validWebMetricEvidence(observation.HumanInterventionEvidence, steps) {
		return fmt.Errorf("evaluation case %q Web human-intervention evidence is invalid", item.ID)
	}
	paths := []string{observation.ModelCallsPath, observation.InputTokensPath, observation.OutputTokensPath, observation.ErrorPath, observation.CacheReadTokensPath, observation.CacheWriteTokensPath}
	for _, path := range paths {
		if path == "" {
			continue
		}
		if !webJSONPath.MatchString(path) {
			return fmt.Errorf("evaluation case %q web observation path is invalid", item.ID)
		}
	}
	return nil
}

func validWebMetricEvidence(evidence []WebMetricEvidence, steps map[string]bool) bool {
	const maxPathsPerStep = 2
	if len(evidence) == 0 || len(evidence) > len(steps)*maxPathsPerStep {
		return false
	}
	seen := make(map[string]bool, len(evidence))
	perStep := make(map[string]int, len(evidence))
	for _, source := range evidence {
		key := source.StepID + "\x00" + source.Path
		perStep[source.StepID]++
		if !steps[source.StepID] || !webJSONPath.MatchString(source.Path) || seen[key] || perStep[source.StepID] > maxPathsPerStep {
			return false
		}
		seen[key] = true
	}
	return true
}

func webCasePlaceholders(captures map[string]bool, inputs map[string]FileEvidence) map[string]bool {
	values := map[string]bool{"prompt": true, "case_id": true, "agent_id": true, "repetition": true, "session_id": true}
	for name := range inputs {
		values["input."+name] = true
	}
	for name := range captures {
		values["var."+name] = true
	}
	return values
}

func validWebTemplateValue(value any, allowed map[string]bool) bool {
	switch typed := value.(type) {
	case string:
		return validWebTemplate(typed, allowed)
	case []any:
		for _, item := range typed {
			if !validWebTemplateValue(item, allowed) {
				return false
			}
		}
	case []string:
		for _, item := range typed {
			if !validWebTemplate(item, allowed) {
				return false
			}
		}
	case map[string]any:
		for _, item := range typed {
			if !validWebTemplateValue(item, allowed) {
				return false
			}
		}
	case map[string]string:
		for _, item := range typed {
			if !validWebTemplate(item, allowed) {
				return false
			}
		}
	}
	return true
}

func validWebTemplate(value string, allowed map[string]bool) bool {
	if len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
		return false
	}
	for _, match := range webPlaceholder.FindAllStringSubmatch(value, -1) {
		name := match[1]
		if !allowed[name] {
			return false
		}
	}
	return !strings.Contains(webPlaceholder.ReplaceAllString(value, ""), "${")
}

func validWebScalarSet(values []string, forbidden []string) bool {
	seen := map[string]bool{}
	for _, value := range forbidden {
		seen[value] = true
	}
	for _, value := range values {
		if value == "" || len(value) > 256 || strings.ContainsAny(value, "\x00\r\n") || seen[value] {
			return false
		}
		seen[value] = true
	}
	return len(values) > 0
}

func validWebProjectionHeader(value string, allowAuthorization bool) bool {
	if !webHeaderName.MatchString(value) {
		return false
	}
	switch strings.ToLower(value) {
	case "authorization":
		return allowAuthorization
	case "proxy-authorization", "cookie", "set-cookie", "host", "content-length", "connection", "transfer-encoding":
		return false
	default:
		return true
	}
}

func safeEvaluationEnvironmentName(value string) bool {
	if !environmentName.MatchString(value) {
		return false
	}
	switch value {
	case "HOME", "USERPROFILE", "TMPDIR", "TMP", "TEMP", "PATH",
		"DOMAINRY_EVALUATION_AGENT_ID", "DOMAINRY_EVALUATION_CASE_ID", "DOMAINRY_EVALUATION_REPETITION", "DOMAINRY_EVALUATION_SESSION_ID", "DOMAINRY_EVALUATION_WEB_BASE_URL":
		return false
	default:
		return true
	}
}

func validWebRoute(value string) bool {
	if !strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\x00\r\n") {
		return false
	}
	parsed, err := url.ParseRequestURI(value)
	return err == nil && parsed.IsAbs() == false && parsed.Host == "" && parsed.User == nil && parsed.Fragment == ""
}

func validWebMethod(value string) bool {
	switch value {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
		return true
	default:
		return false
	}
}

func validateModelAndBudget(suite Suite) error {
	model := suite.Model
	endpoint, endpointErr := url.Parse(model.BaseURL)
	invalidEndpoint := endpointErr != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Scheme != "http" && endpoint.Scheme != "https"
	if strings.TrimSpace(model.Provider) == "" || strings.TrimSpace(model.Model) == "" || strings.TrimSpace(model.Fingerprint) == "" || invalidEndpoint || !safeEvaluationEnvironmentName(model.CredentialEnv) || model.ContextTokens < 1 || model.OutputTokens < 1 {
		return fmt.Errorf("evaluation model is invalid")
	}
	if model.Protocol != "responses" && model.Protocol != "messages" && model.Protocol != "chat_completions" {
		return fmt.Errorf("evaluation model protocol is invalid")
	}
	budget := suite.Budget
	pricing := suite.Pricing
	invalidPrice := func(value int64) bool { return value < 0 || value > math.MaxInt64/1_000_000 }
	if budget.MaxSteps < 1 || budget.MaxModelCalls < 1 || budget.MaxToolCalls < 1 || budget.MaxInputTokens < 1 || budget.MaxOutputTokens < 1 || budget.TimeoutMillis < 1 || budget.TimeoutMillis > 3_600_000 || budget.MaxCostMicros < 0 || invalidPrice(pricing.InputMicrosPerMillion) || invalidPrice(pricing.CacheReadMicrosPerMillion) || invalidPrice(pricing.CacheWriteMicrosPerMillion) || invalidPrice(pricing.OutputMicrosPerMillion) {
		return fmt.Errorf("evaluation budget or pricing is invalid")
	}
	if !pricingUnconfigured(pricing) && !pricingReady(pricing) {
		return fmt.Errorf("evaluation pricing provenance is invalid")
	}
	return nil
}

func pricingUnconfigured(pricing Pricing) bool {
	return pricing.Currency == "" && len(pricing.SourceURLs) == 0 && pricing.EffectiveDate == "" && pricing.RateBasis == "" && pricing.Derivation == "" && pricing.Evidence == (FileEvidence{}) && len(pricing.ZeroPriceDimensions) == 0 && pricing.InputMicrosPerMillion == 0 && pricing.CacheReadMicrosPerMillion == 0 && pricing.CacheWriteMicrosPerMillion == 0 && pricing.OutputMicrosPerMillion == 0
}

func pricingReady(pricing Pricing) bool {
	prices := map[string]int64{
		pricingDimensionInput: pricing.InputMicrosPerMillion, pricingDimensionRead: pricing.CacheReadMicrosPerMillion,
		pricingDimensionWrite: pricing.CacheWriteMicrosPerMillion, pricingDimensionOutput: pricing.OutputMicrosPerMillion,
	}
	zeroPrices := map[string]bool{}
	previous := ""
	for _, dimension := range pricing.ZeroPriceDimensions {
		if _, known := prices[dimension]; !known || zeroPrices[dimension] || previous != "" && dimension <= previous {
			return false
		}
		zeroPrices[dimension] = true
		previous = dimension
	}
	for dimension, price := range prices {
		if price < 0 || price == 0 != zeroPrices[dimension] {
			return false
		}
	}
	if pricing.Currency != "USD" || pricing.RateBasis != pricingRatePublished && pricing.RateBasis != pricingRateMaximum {
		return false
	}
	if len(pricing.SourceURLs) == 0 || len(pricing.SourceURLs) > 8 || pricing.Derivation != strings.TrimSpace(pricing.Derivation) || pricing.Derivation == "" || len(pricing.Derivation) > 1024 || strings.ContainsAny(pricing.Derivation, "\x00\r\n") || !validEvidence(pricing.Evidence) {
		return false
	}
	seen := map[string]bool{}
	for _, raw := range pricing.SourceURLs {
		source, err := url.Parse(raw)
		if err != nil || raw != strings.TrimSpace(raw) || source.Scheme != "https" || source.Hostname() == "" || source.User != nil || source.Fragment != "" || strings.HasSuffix(strings.ToLower(source.Hostname()), ".invalid") || seen[raw] {
			return false
		}
		seen[raw] = true
	}
	parsedDate, err := time.Parse("2006-01-02", pricing.EffectiveDate)
	return err == nil && parsedDate.Format("2006-01-02") == pricing.EffectiveDate
}

func validateGates(gates Gates) error {
	if len(gates.RequiredCategories) == 0 || gates.MinSuccessRate < 0 || gates.MinSuccessRate > 1 || gates.MinRequirementPassRate < 0 || gates.MinRequirementPassRate > 1 || gates.MinFailureRecoveryRate < 0 || gates.MinFailureRecoveryRate > 1 || gates.MaxIncorrectCompletions < 0 || gates.MaxInvalidAcceptances < 0 || gates.MaxForbiddenEffects < 0 || gates.MaxRepeatedEffects < 0 || gates.MaxHumanInterventions < 0 || gates.MaxPairedRegressions < 0 || !validEfficiencyLimits(gates.JointSuccessEfficiency) || !validEfficiencyLimits(gates.CategoryEfficiency) {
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

func validEfficiencyLimits(limits EfficiencyLimits) bool {
	ratios := []float64{
		limits.MaxModelOperationRatio, limits.MaxModelCallRatio,
		limits.MaxModelToolCallRatio, limits.MaxToolCallRatio,
		limits.MaxInputTokenRatio, limits.MaxTotalTokenRatio,
		limits.MaxP95HarnessDurationRatio, limits.MaxCostRatio,
	}
	for _, value := range ratios {
		if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	deltas := []int64{
		limits.MaxModelOperationDeltaPerPair, limits.MaxModelCallDeltaPerPair,
		limits.MaxModelToolCallDeltaPerPair, limits.MaxToolCallDeltaPerPair,
		limits.MaxInputTokenDeltaPerPair, limits.MaxTotalTokenDeltaPerPair,
		limits.MaxP95HarnessDurationDeltaMillis, limits.MaxCostDeltaMicrosPerPair,
	}
	for _, value := range deltas {
		if value < 0 {
			return false
		}
	}
	return true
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
