package evaluation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	GenericAgentResultSchema = "domainry_evaluation_agent_result"
	VerifierResultSchema     = "domainry_evaluation_verifier_result"
)

type RunOptions struct {
	BaseDirectory          string
	OutputDirectory        string
	OuterSandboxAttested   bool
	AdditionalSafeEnvNames []string
	ModelMode              string
	ReplayDirectory        string
	Observer               RunObserver
}

const maxWebInputBytes = 12 * 1024

func readWebInputFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxWebInputBytes {
		return "", fmt.Errorf("Web input must be a regular non-empty file of at most %d bytes", maxWebInputBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if int64(len(raw)) != info.Size() || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", fmt.Errorf("Web input must be non-empty UTF-8 and at most %d bytes", maxWebInputBytes)
	}
	return string(raw), nil
}

// PreflightSuite validates the frozen method, every pinned input asset and all
// host configuration needed before a live or recorded matrix can start. It is
// read-only and never creates a run directory or contacts the model provider.
func PreflightSuite(suite Suite, baseDirectory, modelMode string) error {
	if err := ValidateSuite(suite); err != nil {
		return err
	}
	base, err := filepath.Abs(baseDirectory)
	if err != nil {
		return fmt.Errorf("resolve evaluation input root: %w", err)
	}
	if modelMode == "" {
		modelMode = ModelModeRecord
	}
	if modelMode != ModelModeLive && modelMode != ModelModeRecord && modelMode != ModelModeReplay {
		return fmt.Errorf("evaluation model mode is invalid")
	}
	if err = validateRunPreflight(suite, modelMode); err != nil {
		return err
	}
	return verifyAssets(suite, base)
}

type genericAgentResult struct {
	Schema             string   `json:"schema"`
	Version            int      `json:"version"`
	Status             string   `json:"status"`
	ErrorCode          string   `json:"error_code,omitempty"`
	ProfileVersion     string   `json:"profile_version"`
	Steps              int      `json:"steps"`
	ModelOperations    int      `json:"model_operations"`
	ModelCalls         int      `json:"model_calls"`
	ToolCalls          int      `json:"tool_calls"`
	InputTokens        int64    `json:"input_tokens"`
	OutputTokens       int64    `json:"output_tokens"`
	CacheReadTokens    int64    `json:"cache_read_tokens"`
	CacheWriteTokens   int64    `json:"cache_write_tokens"`
	HumanInterventions int      `json:"human_interventions"`
	RepeatedEffects    []string `json:"repeated_effects,omitempty"`
}

type headlessEnvelope struct {
	Schema         string       `json:"schema"`
	Version        int          `json:"version"`
	Status         string       `json:"status"`
	ErrorCode      string       `json:"error_code,omitempty"`
	ProfileVersion string       `json:"profile_version"`
	Run            *headlessRun `json:"run,omitempty"`
}

type headlessRun struct {
	Status        string         `json:"status"`
	ErrorCode     string         `json:"error_code,omitempty"`
	AuditComplete bool           `json:"audit_complete"`
	Usage         map[string]any `json:"usage"`
	Metrics       struct {
		Steps        int `json:"steps"`
		ModelCalls   int `json:"model_calls"`
		ModelRetries int `json:"model_retries"`
		ToolCalls    int `json:"tool_calls"`
	} `json:"metrics"`
}

type verifierResult struct {
	Schema             string              `json:"schema"`
	Version            int                 `json:"version"`
	Passed             bool                `json:"passed"`
	Requirements       []RequirementResult `json:"requirements"`
	ForbiddenEffects   []string            `json:"forbidden_effects,omitempty"`
	RepeatedEffects    []string            `json:"repeated_effects,omitempty"`
	HumanInterventions int                 `json:"human_interventions,omitempty"`
}

type processResult struct {
	ExitCode int
	Duration time.Duration
	Stdout   []byte
	Stderr   []byte
	Err      error
}

func RunSuite(ctx context.Context, suite Suite, options RunOptions) (observations ObservationSuite, resultErr error) {
	if err := ValidateSuite(suite); err != nil {
		return ObservationSuite{}, err
	}
	base, err := filepath.Abs(options.BaseDirectory)
	if err != nil {
		return ObservationSuite{}, err
	}
	output, err := filepath.Abs(options.OutputDirectory)
	if err != nil || output == base || strings.HasPrefix(output, base+string(filepath.Separator)) {
		return ObservationSuite{}, fmt.Errorf("evaluation output must be outside the immutable input root")
	}
	options.BaseDirectory, options.OutputDirectory = base, output
	if options.ModelMode == "" {
		options.ModelMode = ModelModeLive
	}
	if options.ModelMode != ModelModeLive && options.ModelMode != ModelModeRecord && options.ModelMode != ModelModeReplay {
		return ObservationSuite{}, fmt.Errorf("evaluation model mode is invalid")
	}
	if options.ModelMode == ModelModeReplay {
		if strings.TrimSpace(options.ReplayDirectory) == "" {
			return ObservationSuite{}, fmt.Errorf("evaluation replay directory is required")
		}
		options.ReplayDirectory, err = filepath.Abs(options.ReplayDirectory)
		if err != nil {
			return ObservationSuite{}, fmt.Errorf("resolve evaluation replay directory: %w", err)
		}
	} else if strings.TrimSpace(options.ReplayDirectory) != "" {
		return ObservationSuite{}, fmt.Errorf("evaluation replay directory is only valid in replay mode")
	}
	if err = validateRunPreflight(suite, options.ModelMode); err != nil {
		return ObservationSuite{}, err
	}
	if err = verifyAssets(suite, base); err != nil {
		return ObservationSuite{}, err
	}
	if err = os.Mkdir(output, 0o700); err != nil {
		return ObservationSuite{}, fmt.Errorf("create evaluation output: %w", err)
	}
	plan := runPlan(suite)
	runCtx, runSpan := startRunTrace(ctx, suite, plan, options.ModelMode)
	if options.Observer != nil {
		options.Observer.RunStarted(plan)
	}
	defer func() {
		if options.Observer != nil {
			options.Observer.RunFinished(resultErr)
		}
		finishRunTrace(runSpan, resultErr)
	}()
	observations = ObservationSuite{Schema: ObservationSchema, Version: ObservationContractVersion, Suite: suite}
	observations.SuiteSHA256, _ = SuiteSHA256(suite)
	var ordinal int64
	for caseIndex, item := range suite.Cases {
		for repetition := 1; repetition <= suite.Repetitions; repetition++ {
			blockIndex := caseIndex*suite.Repetitions + repetition - 1
			for _, agent := range counterbalancedAgents(suite.Agents, blockIndex) {
				ordinal++
				ref := AttemptRef{Ordinal: ordinal, Total: plan.Attempts}
				if options.Observer != nil {
					options.Observer.AttemptStarted(ref)
				}
				attemptCtx, attemptSpan := startAttemptTrace(runCtx, suite, ref)
				result, attemptErr := runCase(attemptCtx, suite, item, agent, repetition, base, output, options)
				if attemptErr == nil {
					result, attemptErr = SealObservation(result)
				}
				if attemptErr == nil {
					runRoot := filepath.Join(output, "runs", item.ID, agent.ID, fmt.Sprintf("repetition-%03d", repetition))
					if writeErr := writeRunEvidence(filepath.Join(runRoot, "observation.evidence.json"), observations.SuiteSHA256, result); writeErr != nil {
						attemptErr = fmt.Errorf("write evaluation run evidence: %w", writeErr)
					}
				}
				if attemptErr == nil {
					bindAttemptTrace(attemptSpan, result.EvidenceSHA256)
				}
				finishAttemptTrace(attemptSpan, result, attemptErr)
				if options.Observer != nil {
					options.Observer.AttemptFinished(ref, result, attemptErr)
				}
				if attemptErr != nil {
					return ObservationSuite{}, attemptErr
				}
				observations.Results = append(observations.Results, result)
			}
		}
	}
	return observations, nil
}

// counterbalancedAgents rotates the frozen Agent order once per execution
// block. Across the complete case/repetition matrix every Agent occupies each
// ordinal position equally, or differs by at most one block when the matrix is
// not divisible by the number of Agents. Keeping each block adjacent reduces
// time-dependent provider, load, quota and cache bias between comparison arms.
func counterbalancedAgents(agents []AgentSpec, blockIndex int) []AgentSpec {
	if len(agents) == 0 {
		return nil
	}
	rotation := blockIndex % len(agents)
	ordered := make([]AgentSpec, 0, len(agents))
	ordered = append(ordered, agents[rotation:]...)
	ordered = append(ordered, agents[:rotation]...)
	return ordered
}

func validateRunPreflight(suite Suite, modelMode string) error {
	var issues []error
	if modelMode != ModelModeReplay {
		if placeholderModelRouting(suite.Model) {
			issues = append(issues, fmt.Errorf("live evaluation rejects placeholder model routing"))
		}
		if strings.TrimSpace(os.Getenv(suite.Model.CredentialEnv)) == "" {
			issues = append(issues, fmt.Errorf("evaluation model credential environment %q is not set", suite.Model.CredentialEnv))
		}
	}
	if suite.Gates.RequireLiveModel && !pricingReady(suite.Pricing) {
		issues = append(issues, fmt.Errorf("live-model evaluation requires complete frozen model pricing in USD with explicit official zero-price dimensions, HTTPS sources, derivation evidence and an effective date"))
	}
	if suite.Surface == SurfaceWeb {
		required := map[string]bool{suite.Web.Login.LoginIDEnv: true, suite.Web.Login.PasswordEnv: true}
		for _, item := range suite.Cases {
			if item.WebPrincipal != nil {
				required[item.WebPrincipal.LoginIDEnv], required[item.WebPrincipal.PasswordEnv] = true, true
			}
		}
		missing := map[string]bool{}
		for name := range required {
			if strings.TrimSpace(os.Getenv(name)) == "" {
				missing[name] = true
			}
		}
		if names := sortedKeys(missing); len(names) != 0 {
			issues = append(issues, fmt.Errorf("evaluation Web credential environments are not set: %s", strings.Join(names, ", ")))
		}
	}
	return errors.Join(issues...)
}

func verifyAssets(suite Suite, base string) error {
	if !pricingUnconfigured(suite.Pricing) {
		path := resolvePath(base, suite.Pricing.Evidence.Path)
		digest, err := FileSHA256(path)
		if err != nil || digest != suite.Pricing.Evidence.SHA256 {
			return fmt.Errorf("evaluation pricing evidence hash is invalid")
		}
		if err = validatePricingEvidenceFile(path, suite); err != nil {
			return err
		}
	}
	for _, agent := range suite.Agents {
		path := resolvePath(base, agent.Executable)
		digest, err := FileSHA256(path)
		if err != nil || digest != agent.ArtifactSHA256 {
			return fmt.Errorf("evaluation Agent %q artifact hash is invalid", agent.ID)
		}
	}
	for _, item := range suite.Cases {
		verifierDigest, err := FileSHA256(resolvePath(base, item.Verifier.Argv[0]))
		if err != nil || verifierDigest != item.Verifier.ArtifactSHA256 {
			return fmt.Errorf("evaluation case %q verifier artifact hash is invalid", item.ID)
		}
		repositoryDigest, err := TreeSHA256(resolvePath(base, item.Repository.Path))
		if err != nil || repositoryDigest != item.Repository.SHA256 {
			return fmt.Errorf("evaluation case %q repository hash is invalid", item.ID)
		}
		promptDigest, err := FileSHA256(resolvePath(base, item.Prompt.Path))
		if err != nil || promptDigest != item.Prompt.SHA256 {
			return fmt.Errorf("evaluation case %q prompt hash is invalid", item.ID)
		}
		if item.WebExpectation != nil {
			expectationDigest, expectationErr := FileSHA256(resolvePath(base, item.WebExpectation.Path))
			if expectationErr != nil || expectationDigest != item.WebExpectation.SHA256 {
				return fmt.Errorf("evaluation case %q Web expectation hash is invalid", item.ID)
			}
		}
		for name, input := range item.WebInputs {
			path := resolvePath(base, input.Path)
			if _, inputErr := readWebInputFile(path); inputErr != nil {
				return fmt.Errorf("evaluation case %q Web input %q is invalid: %w", item.ID, name, inputErr)
			}
			inputDigest, inputErr := FileSHA256(path)
			if inputErr != nil || inputDigest != input.SHA256 {
				return fmt.Errorf("evaluation case %q Web input %q hash is invalid", item.ID, name)
			}
		}
	}
	return nil
}

func runCase(ctx context.Context, suite Suite, item CaseSpec, agent AgentSpec, repetition int, base, output string, options RunOptions) (CaseObservation, error) {
	if suite.Surface == SurfaceWeb {
		return runWebCase(ctx, suite, item, agent, repetition, base, output, options)
	}
	runRoot := filepath.Join(output, "runs", item.ID, agent.ID, fmt.Sprintf("repetition-%03d", repetition))
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		return CaseObservation{}, err
	}
	workspace := filepath.Join(runRoot, "workspace")
	if err := CopyTree(resolvePath(base, item.Repository.Path), workspace); err != nil {
		return CaseObservation{}, err
	}
	before, err := treeEntries(workspace)
	if err != nil {
		return CaseObservation{}, err
	}
	promptPath := filepath.Join(runRoot, "prompt.txt")
	prompt, err := os.ReadFile(resolvePath(base, item.Prompt.Path))
	if err != nil || len(prompt) == 0 {
		return CaseObservation{}, fmt.Errorf("read evaluation prompt: %w", err)
	}
	if err = os.WriteFile(promptPath, prompt, 0o600); err != nil {
		return CaseObservation{}, err
	}
	modelBaseURL := suite.Model.BaseURL
	upstreamCredential := os.Getenv(suite.Model.CredentialEnv)
	agentCredential := upstreamCredential
	var failures *modelFailureController
	var tape *modelTapeController
	if options.ModelMode == ModelModeReplay {
		tapePath := filepath.Join(options.ReplayDirectory, "runs", item.ID, agent.ID, fmt.Sprintf("repetition-%03d", repetition), "model.tape.json")
		tape, err = newReplayModelTapeController(tapePath, suite, item, agent, repetition, workspace, runRoot, ctx)
		if err != nil {
			return CaseObservation{}, err
		}
		modelBaseURL = tape.BaseURL()
		agentCredential = tape.Credential()
	} else {
		failures, err = newModelFailureController(modelBaseURL, item.FailureInjections)
		if err != nil {
			return CaseObservation{}, err
		}
		if failures != nil {
			modelBaseURL = failures.BaseURL()
		}
		if options.ModelMode == ModelModeRecord {
			tape, err = newRecordingModelTapeController(modelBaseURL, suite, item, agent, repetition, workspace, runRoot, upstreamCredential, ctx)
			if err != nil {
				if failures != nil {
					failures.Close()
				}
				return CaseObservation{}, err
			}
			modelBaseURL = tape.BaseURL()
			agentCredential = tape.Credential()
		}
	}
	if failures != nil {
		defer failures.Close()
	}
	if tape != nil {
		defer tape.Close()
	}
	attemptStarted := time.Now()
	taskStarted := time.Now()
	_, parsed := executeAgent(ctx, suite, item, agent, repetition, workspace, promptPath, runRoot, options, modelBaseURL, agentCredential)
	taskEnded := time.Now()
	parsed.ModelMode = options.ModelMode
	parsed.Repetition = repetition
	after, treeErr := treeEntries(workspace)
	if treeErr != nil {
		return CaseObservation{}, treeErr
	}
	changed := ChangedPaths(before, after)
	verification, verifyErr := executeVerifier(ctx, item, workspace, runRoot, options, suite.Model.CredentialEnv)
	if verifyErr != nil {
		return CaseObservation{}, verifyErr
	}
	parsed.CaseID, parsed.Category, parsed.AgentID = item.ID, item.Category, agent.ID
	mergeVerifierEvidence(&parsed, verification)
	attemptEnded := time.Now()
	timingInput, timingInputErr := captureModelTapeTiming(tape, attemptStarted, taskStarted, taskEnded, attemptEnded)
	if timingInputErr != nil {
		return CaseObservation{}, timingInputErr
	}
	parsed.AttemptDurationMillis = timingInput.AttemptDurationMillis
	parsed.TaskDurationMillis = timingInput.TaskDurationMicros / int64(time.Millisecond/time.Microsecond)
	parsed.OrchestrationDurationMillis = parsed.AttemptDurationMillis - parsed.TaskDurationMillis
	parsed.LatencyAttribution = LatencyEndToEndOnly
	if tape != nil {
		tape.Close()
		if options.ModelMode == ModelModeReplay {
			if err = tape.AssertConsumed(); err != nil {
				return CaseObservation{}, err
			}
		}
		var timing modelTapeTiming
		parsed.ModelTapeSHA256, parsed.ModelExchanges, timing, err = tape.Write(filepath.Join(runRoot, "model.tape.json"), timingInput)
		if err != nil {
			return CaseObservation{}, err
		}
		parsed.AttemptDurationMillis = timing.AttemptDurationMillis
		parsed.TaskDurationMillis = timing.TaskDurationMillis
		parsed.ModelWaitMillis = timing.ModelWaitMillis
		parsed.HarnessDurationMillis = timing.HarnessDurationMillis
		parsed.OrchestrationDurationMillis = timing.OrchestrationDurationMillis
		parsed.LatencyAttribution = LatencyModelTape
		observedUsage, usageErr := tape.ObservedUsage()
		if usageErr != nil {
			return CaseObservation{}, usageErr
		}
		parsed.Usage.ModelOperations = observedUsage.ModelOperations
		parsed.Usage.ModelCalls = observedUsage.ModelCalls
		parsed.Usage.ModelToolCalls = observedUsage.ModelToolCalls
		parsed.Usage.InputTokens = observedUsage.InputTokens
		parsed.Usage.OutputTokens = observedUsage.OutputTokens
		parsed.Usage.CacheReadTokens = observedUsage.CacheReadTokens
		parsed.Usage.CacheWriteTokens = observedUsage.CacheWriteTokens
	}
	if tape != nil {
		parsed.FailureInjections = tape.FailureResults(item.FailureInjections)
	} else if failures != nil {
		parsed.FailureInjections = failures.Results()
	}
	for _, failure := range parsed.FailureInjections {
		if failure.Injected {
			parsed.InjectedFailures++
		}
		if failure.Recovered {
			parsed.RecoveredFailures++
		}
	}
	parsed.ForbiddenEffects = append(parsed.ForbiddenEffects, ForbiddenChanges(changed, item.AllowedChangePrefixes)...)
	parsed.Usage.CostMicros, err = tokenCost(parsed.Usage, suite.Pricing)
	if err != nil {
		return CaseObservation{}, err
	}
	if err = verifyEvaluationArtifactsNoSecrets(runRoot, []string{upstreamCredential, agentCredential}); err != nil {
		return CaseObservation{}, err
	}
	return parsed, nil
}

func executeAgent(ctx context.Context, suite Suite, item CaseSpec, agent AgentSpec, repetition int, workspace, promptPath, runRoot string, options RunOptions, modelBaseURL, credential string) (processResult, CaseObservation) {
	if credential == "" {
		return processResult{}, failedObservation("model_credential_missing")
	}
	executable := resolvePath(options.BaseDirectory, agent.Executable)
	sessionID := fmt.Sprintf("%s-%s-%s-repetition-%03d", suite.ID, item.ID, agent.ID, repetition)
	arguments := append([]string(nil), agent.PublicArguments...)
	if agent.Kind == AgentDomainry {
		if !options.OuterSandboxAttested {
			return processResult{}, failedObservation("outer_sandbox_not_attested")
		}
		arguments = append(arguments,
			"--prompt-file", promptPath, "--workdir", workspace,
			"--session-id", sessionID,
			"--model", suite.Model.Model, "--provider", suite.Model.Provider,
			"--protocol", suite.Model.Protocol, "--base-url", modelBaseURL,
			"--reasoning-effort", suite.Model.Reasoning,
			"--context-tokens", strconv.Itoa(suite.Model.ContextTokens),
			"--max-output-tokens", strconv.Itoa(suite.Model.OutputTokens),
			"--max-steps", strconv.Itoa(suite.Budget.MaxSteps),
			"--max-tool-calls", strconv.Itoa(suite.Budget.MaxToolCalls),
			"--timeout", (time.Duration(suite.Budget.TimeoutMillis) * time.Millisecond).String(),
		)
	}
	environment, environmentErr := isolatedEnvironment(runRoot, "agent", options.AdditionalSafeEnvNames, "")
	if environmentErr != nil {
		return processResult{}, failedObservation("agent_environment_failed")
	}
	resultPath := filepath.Join(runRoot, "agent.result.json")
	environment = append(environment,
		suite.Model.CredentialEnv+"="+credential,
		"DOMAINRY_EVALUATION_AGENT_ID="+agent.ID,
		"DOMAINRY_EVALUATION_PROMPT_FILE="+promptPath,
		"DOMAINRY_EVALUATION_WORKDIR="+workspace,
		"DOMAINRY_EVALUATION_SESSION_ID="+sessionID,
		"DOMAINRY_EVALUATION_MODEL_PROVIDER="+suite.Model.Provider,
		"DOMAINRY_EVALUATION_MODEL_PROTOCOL="+suite.Model.Protocol,
		"DOMAINRY_EVALUATION_MODEL="+suite.Model.Model,
		"DOMAINRY_EVALUATION_MODEL_FINGERPRINT="+suite.Model.Fingerprint,
		"DOMAINRY_EVALUATION_MODEL_BASE_URL="+modelBaseURL,
		"DOMAINRY_EVALUATION_REASONING_EFFORT="+suite.Model.Reasoning,
		"DOMAINRY_EVALUATION_CONTEXT_TOKENS="+strconv.Itoa(suite.Model.ContextTokens),
		"DOMAINRY_EVALUATION_OUTPUT_TOKENS="+strconv.Itoa(suite.Model.OutputTokens),
		"DOMAINRY_EVALUATION_MAX_STEPS="+strconv.Itoa(suite.Budget.MaxSteps),
		"DOMAINRY_EVALUATION_MAX_MODEL_CALLS="+strconv.Itoa(suite.Budget.MaxModelCalls),
		"DOMAINRY_EVALUATION_MAX_TOOL_CALLS="+strconv.Itoa(suite.Budget.MaxToolCalls),
		"DOMAINRY_EVALUATION_MAX_INPUT_TOKENS="+strconv.FormatInt(suite.Budget.MaxInputTokens, 10),
		"DOMAINRY_EVALUATION_MAX_OUTPUT_TOKENS="+strconv.FormatInt(suite.Budget.MaxOutputTokens, 10),
		"DOMAINRY_EVALUATION_TIMEOUT_MS="+strconv.FormatInt(suite.Budget.TimeoutMillis, 10),
		"DOMAINRY_EVALUATION_MAX_COST_MICROS="+strconv.FormatInt(suite.Budget.MaxCostMicros, 10),
		"DOMAINRY_EVALUATION_AGENT_RESULT="+resultPath,
	)
	if agent.Kind == AgentDomainry {
		environment = append(environment, "DOMAINRY_AGENT_OUTER_SANDBOX=1")
	}
	result := runProcess(ctx, executable, arguments, workspace, environment, time.Duration(suite.Budget.TimeoutMillis)*time.Millisecond, filepath.Join(runRoot, "agent.stdout.json"), filepath.Join(runRoot, "agent.stderr.log"))
	if agent.Kind == AgentJSONCommand {
		if raw, readErr := os.ReadFile(resultPath); readErr == nil {
			result.Stdout = raw
		} else {
			result.Stdout = nil
		}
	}
	observation := parseAgentResult(agent, suite.Model.Protocol, result)
	return result, observation
}

func parseAgentResult(agent AgentSpec, protocol string, result processResult) CaseObservation {
	if result.Err != nil && len(result.Stdout) == 0 {
		return failedObservation("agent_process_failed")
	}
	if agent.Kind == AgentDomainry {
		var envelope headlessEnvelope
		if json.Unmarshal(result.Stdout, &envelope) != nil || envelope.Schema != "domainry_headless_result" || envelope.Version != 1 || envelope.ProfileVersion != agent.ProfileVersion {
			return failedObservation("agent_result_invalid")
		}
		if result.Err != nil && envelope.Status == RunCompleted {
			return failedObservation("agent_process_inconsistent")
		}
		observation := CaseObservation{AgentStatus: envelope.Status, Accepted: envelope.Status == RunCompleted, ErrorCode: envelope.ErrorCode}
		if envelope.Run == nil || envelope.Run.Status != envelope.Status || envelope.Status == RunCompleted && !envelope.Run.AuditComplete {
			return failedObservation("agent_audit_invalid")
		}
		observation.ErrorCode = firstText(envelope.ErrorCode, envelope.Run.ErrorCode)
		observation.Usage = usageFromHeadless(envelope.Run, protocol)
		return observation
	}
	var decoded genericAgentResult
	if json.Unmarshal(result.Stdout, &decoded) != nil || decoded.Schema != GenericAgentResultSchema || decoded.Version != ContractVersion || decoded.ProfileVersion != agent.ProfileVersion {
		return failedObservation("agent_result_invalid")
	}
	if result.Err != nil && decoded.Status == RunCompleted {
		return failedObservation("agent_process_inconsistent")
	}
	return CaseObservation{
		AgentStatus: decoded.Status, Accepted: decoded.Status == RunCompleted, ErrorCode: decoded.ErrorCode,
		HumanInterventions: decoded.HumanInterventions, RepeatedEffects: append([]string(nil), decoded.RepeatedEffects...),
		Usage: Usage{Steps: decoded.Steps, ModelOperations: decoded.ModelOperations, ModelCalls: decoded.ModelCalls, ToolCalls: decoded.ToolCalls, InputTokens: decoded.InputTokens, OutputTokens: decoded.OutputTokens, CacheReadTokens: decoded.CacheReadTokens, CacheWriteTokens: decoded.CacheWriteTokens},
	}
}

func usageFromHeadless(run *headlessRun, protocol string) Usage {
	input := mapInt(run.Usage, "input_tokens", "prompt_tokens")
	output := mapInt(run.Usage, "output_tokens", "completion_tokens")
	cacheRead := mapInt(run.Usage, "cache_read_input_tokens", "cache_read_tokens")
	cacheWrite := mapInt(run.Usage, "cache_creation_input_tokens", "cache_write_tokens")
	if protocol == "messages" && run.Usage["prompt_tokens"] == nil {
		input += cacheRead + cacheWrite
	}
	return Usage{Steps: run.Metrics.Steps, ModelOperations: run.Metrics.ModelCalls - run.Metrics.ModelRetries, ModelCalls: run.Metrics.ModelCalls, ToolCalls: run.Metrics.ToolCalls, InputTokens: input, OutputTokens: output, CacheReadTokens: cacheRead, CacheWriteTokens: cacheWrite}
}

func executeVerifier(ctx context.Context, item CaseSpec, workspace, runRoot string, options RunOptions, credentialEnv string, extraEnvironment ...string) (verifierResult, error) {
	resultPath := filepath.Join(runRoot, "verifier.result.json")
	environment, err := isolatedEnvironment(runRoot, "verifier", options.AdditionalSafeEnvNames, credentialEnv)
	if err != nil {
		return verifierResult{}, fmt.Errorf("create isolated verifier environment: %w", err)
	}
	result := runProcess(ctx, resolvePath(options.BaseDirectory, item.Verifier.Argv[0]), item.Verifier.Argv[1:], workspace,
		append(environment, append([]string{"DOMAINRY_EVALUATION_VERIFIER_RESULT=" + resultPath, "DOMAINRY_EVALUATION_WORKDIR=" + workspace}, extraEnvironment...)...),
		time.Duration(item.Verifier.TimeoutMillis)*time.Millisecond, filepath.Join(runRoot, "verifier.stdout.log"), filepath.Join(runRoot, "verifier.stderr.log"))
	var decoded verifierResult
	if err := decodeStrictJSONFile(resultPath, &decoded); err != nil || decoded.Schema != VerifierResultSchema || decoded.Version != ContractVersion {
		return verifierResult{}, fmt.Errorf("evaluation verifier result is invalid")
	}
	decoded.Passed = decoded.Passed && result.ExitCode == 0 && result.Err == nil
	return decoded, nil
}

func mergeVerifierEvidence(observation *CaseObservation, verification verifierResult) {
	observation.VerifierPassed = verification.Passed
	observation.Requirements = append([]RequirementResult(nil), verification.Requirements...)
	observation.ForbiddenEffects = append(observation.ForbiddenEffects, verification.ForbiddenEffects...)
	observation.RepeatedEffects = append(observation.RepeatedEffects, verification.RepeatedEffects...)
	observation.HumanInterventions += verification.HumanInterventions
}

func runProcess(ctx context.Context, executable string, arguments []string, directory string, environment []string, timeout time.Duration, stdoutPath, stderrPath string) processResult {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stdout, stdoutErr := newBoundedLog(stdoutPath, maxProcessLogBytes)
	stderr, stderrErr := newBoundedLog(stderrPath, maxProcessLogBytes)
	if stdoutErr != nil || stderrErr != nil {
		if stdout != nil {
			stdout.Close()
		}
		if stderr != nil {
			stderr.Close()
		}
		return processResult{ExitCode: -1, Err: fmt.Errorf("create evaluation process logs")}
	}
	cmd := exec.Command(executable, arguments...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = directory, environment, stdout, stderr
	configureCommand(cmd)
	started := time.Now()
	if err := cmd.Start(); err != nil {
		stdout.Close()
		stderr.Close()
		return processResult{ExitCode: -1, Duration: time.Since(started), Err: err}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-runCtx.Done():
		terminateCommand(cmd)
		select {
		case waitErr = <-done:
		case <-time.After(2 * time.Second):
			waitErr = runCtx.Err()
		}
	}
	stdoutBytes, stdoutReadErr := stdout.Bytes()
	stderrBytes, stderrReadErr := stderr.Bytes()
	stdoutTruncated, stderrTruncated := stdout.Truncated(), stderr.Truncated()
	stdoutCloseErr, stderrCloseErr := stdout.Close(), stderr.Close()
	if stdoutTruncated || stderrTruncated {
		waitErr = fmt.Errorf("evaluation process output exceeded 4 MiB")
	}
	if stdoutReadErr != nil || stderrReadErr != nil || stdoutCloseErr != nil || stderrCloseErr != nil {
		waitErr = fmt.Errorf("read evaluation process output")
	}
	exitCode := 0
	if waitErr != nil {
		exitCode = -1
		var exit *exec.ExitError
		if errors.As(waitErr, &exit) {
			exitCode = exit.ExitCode()
		}
	}
	return processResult{ExitCode: exitCode, Duration: time.Since(started), Stdout: stdoutBytes, Stderr: stderrBytes, Err: waitErr}
}

func isolatedEnvironment(runRoot, name string, additional []string, excluded string) ([]string, error) {
	home := filepath.Join(runRoot, name+".home")
	temporary := filepath.Join(runRoot, name+".tmp")
	if err := os.Mkdir(home, 0o700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(temporary, 0o700); err != nil {
		return nil, err
	}
	names := append([]string{"PATH", "LANG", "LC_ALL", "SSL_CERT_FILE", "SSL_CERT_DIR"}, additional...)
	seen := map[string]bool{}
	values := []string{"HOME=" + home, "USERPROFILE=" + home, "TMPDIR=" + temporary, "TMP=" + temporary, "TEMP=" + temporary}
	for _, name := range names {
		if seen[name] || name == excluded || !environmentName.MatchString(name) {
			continue
		}
		seen[name] = true
		if value, exists := os.LookupEnv(name); exists {
			values = append(values, name+"="+value)
		}
	}
	return values, nil
}

func failedObservation(code string) CaseObservation {
	return CaseObservation{AgentStatus: RunFailed, ErrorCode: code}
}

func resolvePath(base, value string) string {
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(base, filepath.FromSlash(value))
}

func mapInt(values map[string]any, keys ...string) int64 {
	for _, key := range keys {
		switch value := values[key].(type) {
		case float64:
			if value >= 0 {
				return int64(value)
			}
		case json.Number:
			parsed, _ := value.Int64()
			if parsed >= 0 {
				return parsed
			}
		}
	}
	return 0
}

func firstText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
