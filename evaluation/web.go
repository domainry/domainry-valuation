package evaluation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxWebResponseBytes = 16 * 1024 * 1024
	maxWebLogBytes      = 16 * 1024 * 1024
	maxWebArtifactBytes = 64 * 1024 * 1024
)

type webTrace struct {
	Schema  string         `json:"schema"`
	Version int            `json:"version"`
	Steps   []webStepTrace `json:"steps"`
}

type webStepTrace struct {
	ID             string `json:"id"`
	Method         string `json:"method"`
	Path           string `json:"path"`
	Attempts       int    `json:"attempts"`
	ResponseStatus int    `json:"response_status"`
	ResponseSHA256 string `json:"response_sha256"`
}

type webCaptureEvidence struct {
	Schema     string            `json:"schema"`
	Version    int               `json:"version"`
	CaseID     string            `json:"case_id"`
	AgentID    string            `json:"agent_id"`
	Repetition int               `json:"repetition"`
	Values     map[string]string `json:"values"`
}

type webCapabilityEvidence struct {
	Schema  string                     `json:"schema"`
	Version int                        `json:"version"`
	Passed  bool                       `json:"passed"`
	Checks  []webCapabilityCheckResult `json:"checks"`
}

type webCapabilityCheckResult struct {
	ID             string                         `json:"id"`
	Path           string                         `json:"path"`
	ResponseStatus int                            `json:"response_status,omitempty"`
	ResponseSHA256 string                         `json:"response_sha256,omitempty"`
	Passed         bool                           `json:"passed"`
	Failure        string                         `json:"failure,omitempty"`
	Assertions     []webCapabilityAssertionResult `json:"assertions,omitempty"`
}

type webCapabilityAssertionResult struct {
	Path     string `json:"path"`
	Operator string `json:"operator"`
	Passed   bool   `json:"passed"`
}

type webSession struct {
	client        *http.Client
	baseURL       string
	token         string
	tokenHead     string
	tokenPref     string
	workspace     string
	workspaceHead string
}

type webProductProcess struct {
	cmd    *exec.Cmd
	done   chan error
	stdout *boundedWebLog
	stderr *boundedWebLog
}

type boundedWebLog struct {
	mu        sync.Mutex
	file      *os.File
	written   int64
	truncated bool
}

func runWebCase(ctx context.Context, suite Suite, item CaseSpec, agent AgentSpec, repetition int, base, output string, options RunOptions) (CaseObservation, error) {
	runRoot := filepath.Join(output, "runs", item.ID, agent.ID, fmt.Sprintf("repetition-%03d", repetition))
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		return CaseObservation{}, err
	}
	workspace := filepath.Join(runRoot, "workspace")
	if err := CopyTree(resolvePath(base, item.Repository.Path), workspace); err != nil {
		return CaseObservation{}, err
	}
	prompt, err := os.ReadFile(resolvePath(base, item.Prompt.Path))
	if err != nil || len(prompt) == 0 {
		return CaseObservation{}, fmt.Errorf("read evaluation prompt: %w", err)
	}
	credential := os.Getenv(suite.Model.CredentialEnv)
	if options.ModelMode == ModelModeReplay && credential == "" {
		credential = "domainry-evaluation-local-replay"
	}
	defaultLoginID := os.Getenv(suite.Web.Login.LoginIDEnv)
	defaultLoginPassword := os.Getenv(suite.Web.Login.PasswordEnv)
	loginIDEnvironment, loginPasswordEnvironment := suite.Web.Login.LoginIDEnv, suite.Web.Login.PasswordEnv
	if item.WebPrincipal != nil {
		loginIDEnvironment, loginPasswordEnvironment = item.WebPrincipal.LoginIDEnv, item.WebPrincipal.PasswordEnv
	}
	loginID := os.Getenv(loginIDEnvironment)
	loginPassword := os.Getenv(loginPasswordEnvironment)
	modelBaseURL := suite.Model.BaseURL
	var failures *modelFailureController
	var tape *modelTapeController
	if options.ModelMode == ModelModeReplay {
		tapePath := filepath.Join(options.ReplayDirectory, "runs", item.ID, agent.ID, fmt.Sprintf("repetition-%03d", repetition), "model.tape.json")
		tape, err = newReplayModelTapeController(tapePath, suite, item, agent, repetition, workspace, runRoot)
		if err != nil {
			return CaseObservation{}, err
		}
		modelBaseURL = tape.BaseURL()
	} else {
		failures, err = newModelFailureController(modelBaseURL, item.FailureInjections)
		if err != nil {
			return CaseObservation{}, err
		}
		if failures != nil {
			modelBaseURL = failures.BaseURL()
		}
		if options.ModelMode == ModelModeRecord {
			tape, err = newRecordingModelTapeController(modelBaseURL, suite, item, agent, repetition, workspace, runRoot, credential)
			if err != nil {
				if failures != nil {
					failures.Close()
				}
				return CaseObservation{}, err
			}
			modelBaseURL = tape.BaseURL()
		}
	}
	if failures != nil {
		defer failures.Close()
	}
	if tape != nil {
		defer tape.Close()
	}

	started := time.Now()
	var product *webProductProcess
	artifactSecrets := []string{credential, defaultLoginPassword, loginPassword}
	defer func() {
		if product != nil {
			product.Stop()
		}
	}()
	observation := CaseObservation{CaseID: item.ID, Repetition: repetition, Category: item.Category, AgentID: agent.ID, ModelMode: options.ModelMode}
	fail := func(code string) {
		observation.AgentStatus, observation.ErrorCode = RunFailed, code
		observation.Accepted = false
		if len(observation.Requirements) == 0 {
			observation.Requirements = failedRequirementResults(item, code)
		}
	}
	if credential == "" {
		fail("model_credential_missing")
	} else if strings.TrimSpace(defaultLoginID) == "" || strings.TrimSpace(defaultLoginPassword) == "" || strings.TrimSpace(loginID) == "" || strings.TrimSpace(loginPassword) == "" {
		fail("web_login_credential_missing")
	} else {
		address, addressErr := reserveWebAddress()
		if addressErr != nil {
			return CaseObservation{}, addressErr
		}
		_, port, splitErr := net.SplitHostPort(address)
		if splitErr != nil {
			return CaseObservation{}, splitErr
		}
		secretRoot, secretErr := os.MkdirTemp("", "domainry-evaluation-web-secrets-")
		if secretErr != nil {
			return CaseObservation{}, secretErr
		}
		defer os.RemoveAll(secretRoot)
		baseURL := "http://" + address
		environment, environmentErr := webProcessEnvironment(suite, item, agent, repetition, workspace, runRoot, secretRoot, address, port, baseURL, modelBaseURL, credential, defaultLoginID, defaultLoginPassword, loginID, loginPassword, options)
		if environmentErr != nil {
			return CaseObservation{}, environmentErr
		}
		process, processErr := startWebProduct(resolvePath(base, agent.Executable), agent.PublicArguments, workspace, environment, runRoot)
		if processErr != nil {
			fail("web_process_start_failed")
		} else {
			product = process
			if readyErr := waitWebReady(ctx, process, baseURL+suite.Web.ReadinessPath, time.Duration(suite.Web.StartupTimeoutMillis)*time.Millisecond); readyErr != nil {
				fail("web_process_not_ready")
			} else {
				session, loginErr := loginWeb(ctx, *suite.Web, baseURL, loginID, loginPassword)
				if loginErr != nil {
					fail("web_login_failed")
				} else {
					artifactSecrets = append(artifactSecrets, session.token)
					checks := make([]WebCapabilityCheck, 0, len(suite.Web.CapabilityChecks)+len(item.WebCapabilityChecks))
					checks = append(checks, suite.Web.CapabilityChecks...)
					checks = append(checks, item.WebCapabilityChecks...)
					capabilities, capabilityFailure := executeWebCapabilityChecks(ctx, session, checks)
					if capabilityErr := writeWebCapabilities(filepath.Join(runRoot, "web.capabilities.json"), capabilities); capabilityErr != nil {
						return CaseObservation{}, capabilityErr
					}
					if capabilityFailure != "" {
						fail(capabilityFailure)
					} else {
						responses, captures, trace, stepsErr := executeWebSteps(ctx, session, suite, item, agent, repetition, string(prompt))
						if traceErr := writeWebTrace(filepath.Join(runRoot, "web.trace.json"), trace); traceErr != nil {
							return CaseObservation{}, traceErr
						}
						capturePath := filepath.Join(runRoot, "web.captures.json")
						if captureErr := writeWebCaptures(capturePath, item.ID, agent.ID, repetition, captures); captureErr != nil {
							return CaseObservation{}, captureErr
						}
						if stepsErr != nil {
							fail("web_step_failed")
						} else {
							observation = webObservation(suite, item, agent, repetition, responses)
							observation.ModelMode = options.ModelMode
							verification, verifyErr := executeVerifier(ctx, item, workspace, runRoot, options, suite.Model.CredentialEnv,
								"DOMAINRY_EVALUATION_WEB_BASE_URL="+baseURL,
								"DOMAINRY_EVALUATION_WEB_LOGIN_ID="+loginID,
								"DOMAINRY_EVALUATION_WEB_LOGIN_PASSWORD="+loginPassword,
								"DOMAINRY_EVALUATION_WEB_TRACE="+filepath.Join(runRoot, "web.trace.json"),
								"DOMAINRY_EVALUATION_WEB_CAPTURES="+capturePath,
								"DOMAINRY_EVALUATION_WEB_EXPECTATION="+resolvePath(base, item.WebExpectation.Path),
							)
							if verifyErr != nil {
								return CaseObservation{}, verifyErr
							}
							observation.VerifierPassed = verification.Passed
							observation.Requirements = verification.Requirements
							observation.ForbiddenEffects = append([]string(nil), verification.ForbiddenEffects...)
							observation.RepeatedEffects = append([]string(nil), verification.RepeatedEffects...)
							observation.HumanInterventions += verification.HumanInterventions
						}
					}
				}
			}
		}
	}
	if product != nil {
		product.Stop()
		product = nil
	}
	observation.DurationMillis = time.Since(started).Milliseconds()
	if options.ModelMode == ModelModeReplay && tape != nil {
		if err = tape.AssertConsumed(); err != nil {
			return CaseObservation{}, err
		}
	}
	if tape != nil {
		tape.Close()
		observation.ModelTapeSHA256, observation.ModelExchanges, err = tape.Write(filepath.Join(runRoot, "model.tape.json"))
		if err != nil {
			return CaseObservation{}, err
		}
		observedUsage, usageErr := tape.ObservedUsage()
		if usageErr != nil {
			return CaseObservation{}, usageErr
		}
		observation.Usage.ModelCalls = observedUsage.ModelCalls
		observation.Usage.ToolCalls = observedUsage.ToolCalls
		observation.Usage.InputTokens = observedUsage.InputTokens
		observation.Usage.OutputTokens = observedUsage.OutputTokens
		observation.Usage.CacheReadTokens = observedUsage.CacheReadTokens
		observation.Usage.CacheWriteTokens = observedUsage.CacheWriteTokens
	}
	if options.ModelMode == ModelModeReplay && tape != nil {
		observation.FailureInjections = tape.FailureResults(item.FailureInjections)
	} else if failures != nil {
		observation.FailureInjections = failures.Results()
	}
	for _, failure := range observation.FailureInjections {
		if failure.Injected {
			observation.InjectedFailures++
		}
		if failure.Recovered {
			observation.RecoveredFailures++
		}
	}
	observation.Usage.CostMicros, err = tokenCost(observation.Usage, suite.Pricing)
	if err != nil {
		return CaseObservation{}, err
	}
	if err = verifyWebArtifactsNoSecrets(runRoot, artifactSecrets); err != nil {
		return CaseObservation{}, err
	}
	return observation, nil
}

func webProcessEnvironment(suite Suite, item CaseSpec, agent AgentSpec, repetition int, workspace, runRoot, secretRoot, address, port, baseURL, modelBaseURL, credential, defaultLoginID, defaultLoginPassword, loginID, loginPassword string, options RunOptions) ([]string, error) {
	environment, err := isolatedEnvironment(runRoot, "agent", options.AdditionalSafeEnvNames, "")
	if err != nil {
		return nil, err
	}
	values := map[string]any{
		"address": address, "port": port, "base_url": baseURL, "run_root": runRoot, "secret_root": secretRoot, "workspace": workspace,
		"database_path":  filepath.Join(workspace, "evaluation.sqlite"),
		"model_provider": suite.Model.Provider, "model_protocol": suite.Model.Protocol, "model": suite.Model.Model,
		"model_fingerprint": suite.Model.Fingerprint, "model_base_url": modelBaseURL, "model_credential": credential,
		"reasoning_effort": suite.Model.Reasoning, "context_tokens": suite.Model.ContextTokens, "output_tokens": suite.Model.OutputTokens,
		"default_login_id": defaultLoginID, "default_login_password": defaultLoginPassword, "login_id": loginID, "login_password": loginPassword,
	}
	for name, value := range suite.Web.Environment {
		expanded, expandErr := expandWebString(value, values)
		if expandErr != nil {
			return nil, fmt.Errorf("expand web environment %s: %w", name, expandErr)
		}
		environment = append(environment, name+"="+expanded)
	}
	model := suite.Web.ModelEnvironment
	environment = append(environment,
		model.Provider+"="+suite.Model.Provider,
		model.Protocol+"="+suite.Model.Protocol,
		model.Model+"="+suite.Model.Model,
		model.BaseURL+"="+modelBaseURL,
		model.Credential+"="+credential,
	)
	optional := map[string]string{
		model.Fingerprint: suite.Model.Fingerprint, model.Reasoning: suite.Model.Reasoning,
		model.ContextTokens: strconv.Itoa(suite.Model.ContextTokens), model.OutputTokens: strconv.Itoa(suite.Model.OutputTokens),
	}
	for name, value := range optional {
		if name != "" {
			environment = append(environment, name+"="+value)
		}
	}
	execution := suite.Web.ExecutionEnvironment
	environment = append(environment,
		execution.MaxSteps+"="+strconv.Itoa(suite.Budget.MaxSteps),
		execution.MaxToolCalls+"="+strconv.Itoa(suite.Budget.MaxToolCalls),
		execution.TimeoutMillis+"="+strconv.FormatInt(suite.Budget.TimeoutMillis, 10),
	)
	sessionID := fmt.Sprintf("%s-%s-%s-repetition-%03d", suite.ID, item.ID, agent.ID, repetition)
	environment = append(environment,
		"DOMAINRY_EVALUATION_AGENT_ID="+agent.ID,
		"DOMAINRY_EVALUATION_CASE_ID="+item.ID,
		"DOMAINRY_EVALUATION_REPETITION="+strconv.Itoa(repetition),
		"DOMAINRY_EVALUATION_SESSION_ID="+sessionID,
		"DOMAINRY_EVALUATION_WEB_BASE_URL="+baseURL,
	)
	return environment, nil
}

func reserveWebAddress() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	address := listener.Addr().String()
	if err = listener.Close(); err != nil {
		return "", err
	}
	return address, nil
}

func startWebProduct(executable string, arguments []string, directory string, environment []string, runRoot string) (*webProductProcess, error) {
	stdout, err := newBoundedWebLog(filepath.Join(runRoot, "agent.stdout.log"))
	if err != nil {
		return nil, err
	}
	stderr, err := newBoundedWebLog(filepath.Join(runRoot, "agent.stderr.log"))
	if err != nil {
		stdout.Close()
		return nil, err
	}
	cmd := exec.Command(executable, arguments...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = directory, environment, stdout, stderr
	configureCommand(cmd)
	if err = cmd.Start(); err != nil {
		stdout.Close()
		stderr.Close()
		return nil, err
	}
	process := &webProductProcess{cmd: cmd, done: make(chan error, 1), stdout: stdout, stderr: stderr}
	go func() { process.done <- cmd.Wait() }()
	return process, nil
}

func newBoundedWebLog(path string) (*boundedWebLog, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &boundedWebLog{file: file}, nil
}

func (log *boundedWebLog) Write(value []byte) (int, error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	want := len(value)
	remaining := maxWebLogBytes - log.written
	if remaining <= 0 {
		log.truncated = true
		return want, nil
	}
	write := value
	if int64(len(write)) > remaining {
		write = write[:remaining]
		log.truncated = true
	}
	written, err := log.file.Write(write)
	log.written += int64(written)
	if err != nil {
		return written, err
	}
	if written != len(write) {
		return written, io.ErrShortWrite
	}
	return want, nil
}

func (log *boundedWebLog) Close() error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.truncated {
		_, _ = log.file.WriteString("\n[domainry-evaluation: log truncated]\n")
	}
	if err := log.file.Sync(); err != nil {
		_ = log.file.Close()
		return err
	}
	return log.file.Close()
}

func (process *webProductProcess) exited() (bool, error) {
	select {
	case err := <-process.done:
		process.done <- err
		return true, err
	default:
		return false, nil
	}
}

func (process *webProductProcess) Stop() {
	if process == nil {
		return
	}
	if exited, _ := process.exited(); !exited {
		terminateCommand(process.cmd)
	}
	select {
	case <-process.done:
	case <-time.After(2 * time.Second):
	}
	_ = process.stdout.Close()
	_ = process.stderr.Close()
}

func waitWebReady(ctx context.Context, process *webProductProcess, endpoint string, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	client := &http.Client{Timeout: time.Second, CheckRedirect: rejectWebRedirect}
	for {
		if exited, err := process.exited(); exited {
			if err != nil {
				return fmt.Errorf("web process exited before readiness: %w", err)
			}
			return errors.New("web process exited before readiness")
		}
		request, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if response, err := client.Do(request); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			_ = response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 300 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("web readiness timeout")
		case <-ticker.C:
		}
	}
}

func loginWeb(ctx context.Context, spec WebSpec, baseURL, loginID, password string) (webSession, error) {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 30 * time.Second, CheckRedirect: rejectWebRedirect}
	body, _ := json.Marshal(map[string]string{spec.Login.LoginIDField: loginID, spec.Login.PasswordField: password})
	request, err := http.NewRequestWithContext(ctx, spec.Login.Method, baseURL+spec.Login.Path, bytes.NewReader(body))
	if err != nil {
		return webSession{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return webSession{}, err
	}
	raw, readErr := readWebBody(response.Body)
	if readErr != nil || response.StatusCode < 200 || response.StatusCode >= 300 {
		return webSession{}, fmt.Errorf("web login returned HTTP %d: %w", response.StatusCode, readErr)
	}
	decoded, err := decodeWebJSON(raw)
	if err != nil {
		return webSession{}, err
	}
	session := webSession{client: client, baseURL: baseURL, tokenHead: spec.Login.TokenHeader, tokenPref: spec.Login.TokenPrefix, workspaceHead: spec.Login.WorkspaceHeader}
	if spec.Login.TokenPath != "" {
		session.token = scalarText(jsonPath(decoded, spec.Login.TokenPath))
		if session.token == "" {
			return webSession{}, errors.New("web login token is missing")
		}
	}
	if spec.Login.WorkspacePath != "" {
		session.workspace = scalarText(jsonPath(decoded, spec.Login.WorkspacePath))
		if session.workspace == "" {
			return webSession{}, errors.New("web login workspace is missing")
		}
	}
	return session, nil
}

func rejectWebRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func executeWebCapabilityChecks(ctx context.Context, session webSession, checks []WebCapabilityCheck) (webCapabilityEvidence, string) {
	evidence := webCapabilityEvidence{Schema: "domainry_evaluation_web_capabilities", Version: ContractVersion, Passed: true}
	for _, check := range checks {
		result := webCapabilityCheckResult{ID: check.ID, Path: check.Path, Passed: true}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, session.baseURL+check.Path, nil)
		if err != nil {
			result.Passed, result.Failure, evidence.Passed = false, "request_invalid", false
			evidence.Checks = append(evidence.Checks, result)
			return evidence, "web_capability_probe_failed"
		}
		request.Header.Set("Accept", "application/json")
		if session.token != "" {
			request.Header.Set(session.tokenHead, session.tokenPref+session.token)
		}
		if session.workspace != "" {
			request.Header.Set(session.workspaceHead, session.workspace)
		}
		response, err := session.client.Do(request)
		if err != nil {
			result.Passed, result.Failure, evidence.Passed = false, "request_failed", false
			evidence.Checks = append(evidence.Checks, result)
			return evidence, "web_capability_probe_failed"
		}
		raw, readErr := readWebBody(response.Body)
		result.ResponseStatus, result.ResponseSHA256 = response.StatusCode, digestBytes(raw)
		if readErr != nil {
			result.Passed, result.Failure, evidence.Passed = false, "response_invalid", false
			evidence.Checks = append(evidence.Checks, result)
			return evidence, "web_capability_probe_failed"
		}
		if !containsInt(check.ExpectedStatus, response.StatusCode) {
			result.Passed, result.Failure, evidence.Passed = false, "status_unavailable", false
			evidence.Checks = append(evidence.Checks, result)
			return evidence, "web_capability_missing"
		}
		decoded, decodeErr := decodeWebJSON(raw)
		if decodeErr != nil {
			result.Passed, result.Failure, evidence.Passed = false, "response_not_json", false
			evidence.Checks = append(evidence.Checks, result)
			return evidence, "web_capability_probe_failed"
		}
		for _, assertion := range check.Assertions {
			passed := webCapabilityAssertionPassed(decoded, assertion)
			result.Assertions = append(result.Assertions, webCapabilityAssertionResult{Path: assertion.Path, Operator: assertion.Operator, Passed: passed})
			if !passed {
				result.Passed, result.Failure, evidence.Passed = false, "assertion_failed", false
			}
		}
		evidence.Checks = append(evidence.Checks, result)
		if !result.Passed {
			return evidence, "web_capability_missing"
		}
	}
	return evidence, ""
}

func webCapabilityAssertionPassed(response any, assertion WebCapabilityAssertion) bool {
	value := jsonPath(response, assertion.Path)
	switch assertion.Operator {
	case WebCapabilityNonempty:
		switch typed := value.(type) {
		case []any:
			return len(typed) > 0
		case map[string]any:
			return len(typed) > 0
		case string:
			return strings.TrimSpace(typed) != ""
		default:
			return scalarText(value) != ""
		}
	case WebCapabilityEquals:
		return scalarText(value) == assertion.Value
	case WebCapabilityContainsObject:
		items, ok := value.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			matched := true
			for path, expected := range assertion.Match {
				if scalarText(jsonPath(item, path)) != expected {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
	}
	return false
}

func executeWebSteps(ctx context.Context, session webSession, suite Suite, item CaseSpec, agent AgentSpec, repetition int, prompt string) (map[string]any, map[string]string, webTrace, error) {
	values := map[string]any{
		"prompt": prompt, "case_id": item.ID, "agent_id": agent.ID, "repetition": repetition,
		"session_id": fmt.Sprintf("%s-%s-%s-repetition-%03d", suite.ID, item.ID, agent.ID, repetition),
	}
	responses := map[string]any{}
	captures := map[string]string{}
	trace := webTrace{Schema: "domainry_evaluation_web_trace", Version: ContractVersion}
	for _, step := range item.WebSteps {
		decoded, stepTrace, err := executeWebStep(ctx, session, step, values)
		trace.Steps = append(trace.Steps, stepTrace)
		if err != nil {
			return responses, captures, trace, err
		}
		responses[step.ID] = decoded
		for name, path := range step.Captures {
			value := jsonPath(decoded, path)
			text := scalarText(value)
			if value == nil || text == "" {
				return responses, captures, trace, fmt.Errorf("web step %s capture %s is missing or not scalar", step.ID, name)
			}
			values["var."+name] = text
			captures[name] = text
		}
	}
	return responses, captures, trace, nil
}

func executeWebStep(ctx context.Context, session webSession, step WebStep, values map[string]any) (any, webStepTrace, error) {
	trace := webStepTrace{ID: step.ID, Method: step.Method}
	deadline := time.Time{}
	if step.Poll != nil {
		deadline = time.Now().Add(time.Duration(step.Poll.TimeoutMillis) * time.Millisecond)
	}
	for {
		trace.Attempts++
		path, err := expandWebString(step.Path, values)
		if err != nil {
			return nil, trace, err
		}
		if !validWebRoute(path) {
			return nil, trace, fmt.Errorf("web step %s expanded to an invalid route", step.ID)
		}
		trace.Path = path
		bodyValue, err := expandWebValue(step.Body, values)
		if err != nil {
			return nil, trace, err
		}
		var body io.Reader
		if step.Body != nil {
			raw, marshalErr := json.Marshal(bodyValue)
			if marshalErr != nil {
				return nil, trace, marshalErr
			}
			body = bytes.NewReader(raw)
		}
		request, err := http.NewRequestWithContext(ctx, step.Method, session.baseURL+path, body)
		if err != nil {
			return nil, trace, err
		}
		request.Header.Set("Accept", "application/json")
		if step.Body != nil {
			request.Header.Set("Content-Type", "application/json")
		}
		if session.token != "" {
			request.Header.Set(session.tokenHead, session.tokenPref+session.token)
		}
		if session.workspace != "" {
			request.Header.Set(session.workspaceHead, session.workspace)
		}
		for name, value := range step.Headers {
			expanded, expandErr := expandWebString(value, values)
			if expandErr != nil {
				return nil, trace, expandErr
			}
			if strings.ContainsAny(expanded, "\x00\r\n") {
				return nil, trace, fmt.Errorf("web step %s expanded header %s to an invalid value", step.ID, name)
			}
			request.Header.Set(name, expanded)
		}
		response, err := session.client.Do(request)
		if err != nil {
			return nil, trace, err
		}
		raw, err := readWebBody(response.Body)
		trace.ResponseStatus, trace.ResponseSHA256 = response.StatusCode, digestBytes(raw)
		if err != nil {
			return nil, trace, err
		}
		if !containsInt(step.ExpectedStatus, response.StatusCode) {
			return nil, trace, fmt.Errorf("web step %s returned HTTP %d", step.ID, response.StatusCode)
		}
		decoded, err := decodeWebJSON(raw)
		if err != nil {
			return nil, trace, fmt.Errorf("decode web step %s: %w", step.ID, err)
		}
		if step.Poll == nil || containsString(step.Poll.Values, scalarText(jsonPath(decoded, step.Poll.Path))) {
			return decoded, trace, nil
		}
		if time.Now().After(deadline) {
			return nil, trace, fmt.Errorf("web step %s poll timed out", step.ID)
		}
		select {
		case <-ctx.Done():
			return nil, trace, ctx.Err()
		case <-time.After(time.Duration(step.Poll.IntervalMillis) * time.Millisecond):
		}
	}
}

func webObservation(suite Suite, item CaseSpec, agent AgentSpec, repetition int, responses map[string]any) CaseObservation {
	result := CaseObservation{CaseID: item.ID, Repetition: repetition, Category: item.Category, AgentID: agent.ID}
	spec := item.WebObservation
	response := responses[spec.StepID]
	status := scalarText(jsonPath(response, spec.StatusPath))
	switch {
	case containsString(spec.CompletedValues, status):
		result.AgentStatus, result.Accepted = RunCompleted, true
	case containsString(spec.CancelledValues, status):
		result.AgentStatus = RunCancelled
	default:
		result.AgentStatus = RunFailed
	}
	if spec.ErrorPath != "" {
		result.ErrorCode = scalarText(jsonPath(response, spec.ErrorPath))
	}
	usage, ok := webUsage(response, *spec)
	if !ok {
		result.AgentStatus, result.Accepted, result.ErrorCode = RunFailed, false, "web_observation_invalid"
	} else {
		result.Usage = usage
	}
	if spec.HumanInterventionsPath != "" {
		result.HumanInterventions = int(integerValue(jsonPath(response, spec.HumanInterventionsPath)))
	}
	return result
}

func webUsage(response any, spec WebObservationSpec) (Usage, bool) {
	toolCalls, ok := webObservationInteger(response, spec.ToolCallsPath)
	if !ok {
		return Usage{}, false
	}
	usage := Usage{ToolCalls: int(toolCalls)}
	optional := []struct {
		path  string
		apply func(int64)
	}{
		{spec.ModelCallsPath, func(value int64) { usage.ModelCalls = int(value) }},
		{spec.InputTokensPath, func(value int64) { usage.InputTokens = value }},
		{spec.OutputTokensPath, func(value int64) { usage.OutputTokens = value }},
		{spec.CacheReadTokensPath, func(value int64) { usage.CacheReadTokens = value }},
		{spec.CacheWriteTokensPath, func(value int64) { usage.CacheWriteTokens = value }},
	}
	for _, field := range optional {
		if field.path == "" {
			continue
		}
		value, present := webObservationInteger(response, field.path)
		if !present {
			return Usage{}, false
		}
		field.apply(value)
	}
	return usage, true
}

func webObservationInteger(response any, path string) (int64, bool) {
	value := jsonPath(response, path)
	if value == nil {
		return 0, false
	}
	parsed := integerValue(value)
	return parsed, parsed >= 0
}

func expandWebValue(value any, values map[string]any) (any, error) {
	switch typed := value.(type) {
	case string:
		matches := webPlaceholder.FindAllStringSubmatch(typed, -1)
		if len(matches) == 1 && matches[0][0] == typed {
			value, ok := values[matches[0][1]]
			if !ok {
				return nil, fmt.Errorf("web template value %q is unavailable", matches[0][1])
			}
			return value, nil
		}
		return expandWebString(typed, values)
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			expanded, err := expandWebValue(item, values)
			if err != nil {
				return nil, err
			}
			out[index] = expanded
		}
		return out, nil
	case []string:
		out := make([]string, len(typed))
		for index, item := range typed {
			expanded, err := expandWebString(item, values)
			if err != nil {
				return nil, err
			}
			out[index] = expanded
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			expanded, err := expandWebValue(item, values)
			if err != nil {
				return nil, err
			}
			out[key] = expanded
		}
		return out, nil
	case map[string]string:
		out := make(map[string]string, len(typed))
		for key, item := range typed {
			expanded, err := expandWebString(item, values)
			if err != nil {
				return nil, err
			}
			out[key] = expanded
		}
		return out, nil
	default:
		return value, nil
	}
}

func expandWebString(value string, values map[string]any) (string, error) {
	var firstErr error
	out := webPlaceholder.ReplaceAllStringFunc(value, func(match string) string {
		parts := webPlaceholder.FindStringSubmatch(match)
		replacement, ok := values[parts[1]]
		if !ok {
			firstErr = fmt.Errorf("web template value %q is unavailable", parts[1])
			return match
		}
		return scalarText(replacement)
	})
	return out, firstErr
}

func jsonPath(value any, path string) any {
	current := value
	for _, part := range strings.Split(path, ".") {
		switch typed := current.(type) {
		case map[string]any:
			var ok bool
			current, ok = typed[part]
			if !ok {
				return nil
			}
		case []any:
			if part == "length" {
				current = json.Number(strconv.Itoa(len(typed)))
				continue
			}
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(typed) {
				return nil
			}
			current = typed[index]
		default:
			return nil
		}
	}
	return current
}

func scalarText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return ""
	}
}

func integerValue(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Int64()
		if err == nil {
			return parsed
		}
	case float64:
		if typed >= 0 && typed == float64(int64(typed)) {
			return int64(typed)
		}
	case int:
		return int64(typed)
	case int64:
		return typed
	}
	return -1
}

func decodeWebJSON(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("web response has trailing JSON")
	}
	return value, nil
}

func readWebBody(body io.ReadCloser) ([]byte, error) {
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, maxWebResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxWebResponseBytes {
		return nil, fmt.Errorf("web response exceeds %d bytes", maxWebResponseBytes)
	}
	return raw, nil
}

func writeWebTrace(path string, trace webTrace) error {
	raw, err := json.MarshalIndent(trace, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o600)
}

func writeWebCapabilities(path string, evidence webCapabilityEvidence) error {
	raw, err := json.MarshalIndent(evidence, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o600)
}

func writeWebCaptures(path, caseID, agentID string, repetition int, values map[string]string) error {
	raw, err := json.MarshalIndent(webCaptureEvidence{Schema: "domainry_evaluation_web_captures", Version: ContractVersion, CaseID: caseID, AgentID: agentID, Repetition: repetition, Values: values}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o600)
}

func verifyWebArtifactsNoSecrets(root string, values []string) error {
	secrets := make([][]byte, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		if len(value) < 8 || seen[value] {
			continue
		}
		seen[value] = true
		secrets = append(secrets, []byte(value))
	}
	return filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		relative, _ := filepath.Rel(root, path)
		if !info.Mode().IsRegular() {
			return fmt.Errorf("web evaluation artifact %s is not a regular file", filepath.ToSlash(relative))
		}
		if info.Size() > maxWebArtifactBytes {
			return fmt.Errorf("web evaluation artifact %s exceeds %d bytes", filepath.ToSlash(relative), maxWebArtifactBytes)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, secret := range secrets {
			if bytes.Contains(raw, secret) {
				return fmt.Errorf("web evaluation artifact %s contains a sensitive value", filepath.ToSlash(relative))
			}
		}
		return nil
	})
}

func failedRequirementResults(item CaseSpec, code string) []RequirementResult {
	results := make([]RequirementResult, 0, len(item.Requirements))
	for _, requirement := range item.Requirements {
		results = append(results, RequirementResult{ID: requirement.ID, Explanation: code})
	}
	return results
}

func containsInt(values []int, target int) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
