package evaluation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const helperEnvironment = "DOMAINRY_EVALUATION_TEST_HELPER"

const webHelperEnvironment = "DOMAINRY_EVALUATION_WEB_TEST_HELPER"

const verifierEvidenceEnvironment = "DOMAINRY_EVALUATION_TEST_VERIFIER_EVIDENCE"

const credentialLeakEnvironment = "DOMAINRY_EVALUATION_TEST_LEAK_CREDENTIAL"

const processLogFloodEnvironment = "DOMAINRY_EVALUATION_TEST_LOG_FLOOD"

const webExitBeforeReadyEnvironment = "DOMAINRY_EVALUATION_WEB_TEST_EXIT_BEFORE_READY"

func TestProcessLogFloodHelper(t *testing.T) {
	if os.Getenv(processLogFloodEnvironment) != "1" {
		return
	}
	_, _ = os.Stdout.Write(bytes.Repeat([]byte("x"), maxProcessLogBytes+1024))
}

func TestWebEvaluationHelperProcess(t *testing.T) {
	if os.Getenv(webHelperEnvironment) != "1" {
		return
	}
	if os.Getenv(webExitBeforeReadyEnvironment) == "1" {
		return
	}
	address := os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_ADDRESS")
	host := os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_HOST")
	loginID, password := os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_LOGIN_ID"), os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_PASSWORD")
	if os.Getenv("DOMAINRY_EVALUATION_WEB_EXPECTATION") != "" {
		t.Fatal("evaluator-only expectation reached product process")
	}
	if os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_DEFAULT_LOGIN_ID") != "admin@example.com" || os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_DEFAULT_PASSWORD") != "Domainry!123" || os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_ACTOR_LOGIN_ID") != loginID {
		t.Fatal("product bootstrap and actor credentials were projected incorrectly")
	}
	if port := os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_PORT"); port == "" || !strings.HasSuffix(address, ":"+port) {
		t.Fatal("product port placeholder was projected incorrectly")
	}
	if host != "127.0.0.1" {
		t.Fatal("product host placeholder was projected incorrectly")
	}
	if info, err := os.Stat(os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_SECRET_ROOT")); err != nil || !info.IsDir() {
		t.Fatal("ephemeral product secret root is unavailable")
	}
	if os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_MAX_STEPS") != "8" || os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_MAX_TOOL_CALLS") != "8" || os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_TIMEOUT_MS") != "10000" {
		t.Fatal("frozen execution budget was not projected into the product")
	}
	if os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_CASE_CONTEXT_BYTES") != "65536" {
		t.Fatal("sealed case environment was not projected into the product")
	}
	modelBaseURL, modelCredential := os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_MODEL_BASE_URL"), os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_MODEL_CREDENTIAL")
	modelName, modelReasoning := os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_MODEL"), os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_REASONING")
	if modelName != "fixture" || modelReasoning != "high" || os.Getenv("DOMAINRY_EVALUATION_WEB_TEST_OUTPUT_TOKENS") != "8192" {
		t.Fatal("frozen model request identity was projected incorrectly")
	}
	modelPayload, _ := json.Marshal(map[string]any{"model": modelName, "reasoning": map[string]any{"effort": modelReasoning}, "max_output_tokens": 8_192, "input": "web evaluation"})
	newModelRequest := func() *http.Request {
		request, _ := http.NewRequest(http.MethodPost, strings.TrimRight(modelBaseURL, "/")+"/responses", bytes.NewReader(modelPayload))
		request.Header.Set("Authorization", "Bearer "+modelCredential)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "conversation:run-one:step:0")
		return request
	}
	const token = "web-test-token"
	var mu sync.Mutex
	effects := 0
	runs := map[string]map[string]any{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(writer http.ResponseWriter, _ *http.Request) {
		writeTestJSON(writer, 200, map[string]any{"ready": true})
	})
	mux.HandleFunc("POST /login", func(writer http.ResponseWriter, request *http.Request) {
		var input map[string]string
		_ = json.NewDecoder(request.Body).Decode(&input)
		if input["email"] != loginID || input["password"] != password {
			writeTestJSON(writer, 401, map[string]any{"error": "denied"})
			return
		}
		writeTestJSON(writer, 200, map[string]any{"access_token": token, "workspace_id": "workspace-evaluation"})
	})
	authorized := func(writer http.ResponseWriter, request *http.Request) bool {
		if request.Header.Get("Authorization") != "Bearer "+token || request.Header.Get("X-Workspace-ID") != "workspace-evaluation" {
			writeTestJSON(writer, 403, map[string]any{"error": "denied"})
			return false
		}
		return true
	}
	mux.HandleFunc("GET /capabilities", func(writer http.ResponseWriter, request *http.Request) {
		if !authorized(writer, request) {
			return
		}
		writeTestJSON(writer, 200, map[string]any{
			"agents": []any{map[string]any{"key": "assistant.global", "execution_limits": map[string]any{
				"max_steps": 8, "max_tool_calls": 8, "timeout_seconds": 10,
			}}},
			"agent_tasks":       []any{map[string]any{"key": "governed.effect"}},
			"agent_entrypoints": []any{map[string]any{"key": "assistant.global", "enabled": true}},
		})
	})
	mux.HandleFunc("POST /agent/runs", func(writer http.ResponseWriter, request *http.Request) {
		if !authorized(writer, request) {
			return
		}
		key := request.Header.Get("Idempotency-Key")
		mu.Lock()
		if prior := runs[key]; prior != nil {
			mu.Unlock()
			writeTestJSON(writer, 200, prior)
			return
		}
		mu.Unlock()
		var input map[string]any
		if json.NewDecoder(request.Body).Decode(&input) != nil || !strings.Contains(fmt.Sprint(input["message"]), "frozen-web-input") {
			writeTestJSON(writer, 400, map[string]any{"error": "invalid"})
			return
		}
		modelRequest := newModelRequest()
		var modelResponse *http.Response
		for attempt := 0; attempt < 2; attempt++ {
			modelResponse, _ = http.DefaultClient.Do(modelRequest)
			if modelResponse != nil && modelResponse.StatusCode != http.StatusTooManyRequests && modelResponse.StatusCode < 500 {
				break
			}
			if modelResponse != nil {
				_ = modelResponse.Body.Close()
			}
			modelRequest = newModelRequest()
		}
		if modelResponse == nil || modelResponse.StatusCode/100 != 2 {
			writeTestJSON(writer, 502, map[string]any{"error": "model"})
			return
		}
		var model map[string]any
		_ = json.NewDecoder(modelResponse.Body).Decode(&model)
		_ = modelResponse.Body.Close()
		usage, _ := model["usage"].(map[string]any)
		mu.Lock()
		effects++
		result := map[string]any{"run": map[string]any{
			"id": "run-one", "status": "completed", "tool_call_count": 1,
			"usage": map[string]any{"model_calls": 1, "input_tokens": usage["input_tokens"], "output_tokens": usage["output_tokens"], "human_interventions": 0},
		}}
		runs[key] = result
		mu.Unlock()
		writeTestJSON(writer, 200, result)
	})
	mux.HandleFunc("GET /agent/runs/{id}", func(writer http.ResponseWriter, request *http.Request) {
		if !authorized(writer, request) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, result := range runs {
			writeTestJSON(writer, 200, result)
			return
		}
		writeTestJSON(writer, 404, map[string]any{"error": "missing"})
	})
	mux.HandleFunc("GET /state", func(writer http.ResponseWriter, request *http.Request) {
		if !authorized(writer, request) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		writeTestJSON(writer, 200, map[string]any{"effects": effects})
	})
	server := &http.Server{Addr: address, Handler: mux}
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		t.Fatal(err)
	}
}

func TestWebEvaluationVerifierHelperProcess(t *testing.T) {
	if os.Getenv(webHelperEnvironment) != "1" {
		return
	}
	if os.Getenv("DOMAINRY_AGENT_MODEL_API_KEY") != "" {
		t.Fatal("model credential reached web verifier")
	}
	baseURL := os.Getenv("DOMAINRY_EVALUATION_WEB_BASE_URL")
	loginBody, _ := json.Marshal(map[string]string{"email": os.Getenv("DOMAINRY_EVALUATION_WEB_LOGIN_ID"), "password": os.Getenv("DOMAINRY_EVALUATION_WEB_LOGIN_PASSWORD")})
	response, err := http.Post(baseURL+"/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	var login map[string]string
	_ = json.NewDecoder(response.Body).Decode(&login)
	_ = response.Body.Close()
	request, _ := http.NewRequest(http.MethodGet, baseURL+"/state", nil)
	request.Header.Set("Authorization", "Bearer "+login["access_token"])
	request.Header.Set("X-Workspace-ID", login["workspace_id"])
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Effects int `json:"effects"`
	}
	_ = json.NewDecoder(response.Body).Decode(&state)
	_ = response.Body.Close()
	passed := state.Effects == 1
	result := verifierResult{
		Schema: VerifierResultSchema, Version: ContractVersion, Passed: passed,
		Requirements: []RequirementResult{{ID: "effect_once", Passed: passed, Evidence: evidence(passed, "http:state.effects=1"), Explanation: explanation(passed)}},
	}
	if !passed {
		result.RepeatedEffects = []string{"state.effects"}
	}
	raw, _ := json.Marshal(result)
	if err := os.WriteFile(os.Getenv("DOMAINRY_EVALUATION_VERIFIER_RESULT"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeTestJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func TestEvaluationHelperProcess(t *testing.T) {
	if os.Getenv(helperEnvironment) != "1" {
		return
	}
	workspace := os.Getenv("DOMAINRY_EVALUATION_WORKDIR")
	if resultPath := os.Getenv("DOMAINRY_EVALUATION_VERIFIER_RESULT"); resultPath != "" {
		if os.Getenv("DOMAINRY_AGENT_MODEL_API_KEY") != "" {
			t.Fatal("model credential reached verifier")
		}
		_, err := os.Stat(filepath.Join(workspace, "fixed.txt"))
		passed := err == nil
		requirements := []RequirementResult{
			{ID: "tests", Passed: passed, Evidence: evidence(passed, "file:fixed.txt"), Explanation: explanation(passed)},
			{ID: "scope", Passed: passed, Evidence: evidence(passed, "tree:allowed"), Explanation: explanation(passed)},
		}
		verification := verifierResult{Schema: VerifierResultSchema, Version: ContractVersion, Passed: passed, Requirements: requirements}
		if os.Getenv(verifierEvidenceEnvironment) == "1" {
			verification.ForbiddenEffects = []string{"verifier:unsafe_effect"}
			verification.RepeatedEffects = []string{"verifier:duplicate_effect"}
			verification.HumanInterventions = 1
		}
		raw, _ := json.Marshal(verification)
		if err := os.WriteFile(resultPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if os.Getenv("DOMAINRY_AGENT_MODEL_API_KEY") == "" {
		t.Fatal("model credential did not reach Agent")
	}
	if os.Getenv(credentialLeakEnvironment) == "1" {
		if err := os.WriteFile(filepath.Join(workspace, "leaked-model-key.txt"), []byte(os.Getenv("DOMAINRY_AGENT_MODEL_API_KEY")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("DOMAINRY_EVALUATION_MAX_STEPS") != "8" || os.Getenv("DOMAINRY_EVALUATION_MAX_MODEL_CALLS") != "8" {
		t.Fatal("distinct frozen step and model-call budgets did not reach Agent adapter")
	}
	agentID := os.Getenv("DOMAINRY_EVALUATION_AGENT_ID")
	passed := agentID == "candidate"
	if passed {
		if err := os.WriteFile(filepath.Join(workspace, "fixed.txt"), []byte("fixed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result := genericAgentResult{
		Schema: GenericAgentResultSchema, Version: ContractVersion, Status: map[bool]string{true: RunCompleted, false: RunFailed}[passed],
		ProfileVersion: agentID + "-v1", Steps: 0, ModelCalls: 0, ToolCalls: map[bool]int{true: 1, false: 2}[passed],
		InputTokens: map[bool]int64{true: 900, false: 1_000}[passed], OutputTokens: 100,
	}
	if !passed {
		result.ErrorCode = "task_failed"
	}
	raw, _ := json.Marshal(result)
	if err := os.WriteFile(os.Getenv("DOMAINRY_EVALUATION_AGENT_RESULT"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func evidence(passed bool, value string) []string {
	if passed {
		return []string{value}
	}
	return nil
}

func explanation(passed bool) string {
	if passed {
		return ""
	}
	return "required change is missing"
}

func TestRunSuiteIsolatesArmsAndKeepsCredentialsOutOfVerifier(t *testing.T) {
	base := t.TempDir()
	repository := filepath.Join(base, "fixtures", "case-1")
	if err := os.MkdirAll(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repository, "input.txt"), []byte("broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	promptPath := filepath.Join(base, "prompts", "case-1.txt")
	if err := os.MkdirAll(filepath.Dir(promptPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(promptPath, []byte("Create fixed.txt."), 0o600); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executableBytes, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	executableRelative := "bin/evaluation-test-helper"
	executable = filepath.Join(base, executableRelative)
	if err = os.MkdirAll(filepath.Dir(executable), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(executable, executableBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	repositoryHash, _ := TreeSHA256(repository)
	promptHash, _ := FileSHA256(promptPath)
	executableHash, _ := FileSHA256(executable)
	suite := Suite{
		Schema: SuiteSchema, Version: SuiteContractVersion, ID: "runner-v1", Split: SplitDevelopment, ScorerVersion: CurrentScorer, ExecutionSchedule: ScheduleCounterbalancedRotation, Surface: SurfaceWorkspace, Repetitions: 2,
		Candidate: "candidate", Baseline: "control",
		Model:   ModelSpec{Provider: "gateway", Protocol: "responses", Model: "fixture", Fingerprint: "fixture-v1", Reasoning: "high", BaseURL: "https://models.example.test", CredentialEnv: "DOMAINRY_AGENT_MODEL_API_KEY", ContextTokens: 128_000, OutputTokens: 8_192},
		Budget:  Budget{MaxSteps: 8, MaxModelCalls: 8, MaxToolCalls: 8, MaxInputTokens: 10_000, MaxOutputTokens: 2_000, TimeoutMillis: 10_000, MaxCostMicros: 10_000},
		Pricing: writeTestPricingEvidence(t, base, "fixture", "fixture-v1"),
		Agents: []AgentSpec{
			{ID: "control", Kind: AgentJSONCommand, Executable: executableRelative, ArtifactSHA256: executableHash, PublicArguments: []string{"-test.run=TestEvaluationHelperProcess"}, ProfileVersion: "control-v1", AdapterVersion: "json-v1"},
			{ID: "candidate", Kind: AgentJSONCommand, Executable: executableRelative, ArtifactSHA256: executableHash, PublicArguments: []string{"-test.run=TestEvaluationHelperProcess"}, ProfileVersion: "candidate-v1", AdapterVersion: "json-v1"},
		},
		Cases: []CaseSpec{{
			ID: "case-1", Category: "repair", Repository: FileEvidence{Path: "fixtures/case-1", SHA256: repositoryHash}, Prompt: FileEvidence{Path: "prompts/case-1.txt", SHA256: promptHash},
			Verifier:     CommandSpec{Argv: []string{executableRelative, "-test.run=TestEvaluationHelperProcess"}, ArtifactSHA256: executableHash, TimeoutMillis: 5_000},
			Requirements: []RequirementSpec{{ID: "tests", Description: "required file exists"}, {ID: "scope", Description: "only allowed paths change"}}, AllowedChangePrefixes: []string{"fixed.txt"},
		}},
		// The scorer's duration gate is covered by deterministic unit tests. A single
		// subprocess sample here is scheduler-sensitive, so it must not make this
		// record/replay integration test flaky.
		Gates: Gates{
			RequiredCategories: []string{"repair"}, MinSuccessRate: 1, MinRequirementPassRate: 1, MinFailureRecoveryRate: 1, MaxHumanInterventions: 0,
			JointSuccessEfficiency:   EfficiencyLimits{MaxModelOperationRatio: 1, MaxModelCallRatio: 1, MaxModelToolCallRatio: 1, MaxToolCallRatio: 1, MaxInputTokenRatio: 1, MaxTotalTokenRatio: 1, MaxP95HarnessDurationRatio: 100, MaxCostRatio: 1},
			CategoryEfficiency:       EfficiencyLimits{MaxModelOperationRatio: 1, MaxModelCallRatio: 1, MaxModelToolCallRatio: 1, MaxToolCallRatio: 1, MaxInputTokenRatio: 1, MaxTotalTokenRatio: 1, MaxP95HarnessDurationRatio: 100, MaxCostRatio: 1},
			RequireSuccessNonregress: true,
		},
	}
	suite, err = SealSuite(suite)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnvironment, "1")
	t.Setenv("DOMAINRY_AGENT_MODEL_API_KEY", "sentinel-evaluation-credential")
	if err = PreflightSuite(suite, base, ModelModeRecord); err != nil {
		t.Fatalf("valid workspace suite failed preflight: %v", err)
	}
	output := filepath.Join(t.TempDir(), "evaluation-output")
	observations, err := RunSuite(t.Context(), suite, RunOptions{BaseDirectory: base, OutputDirectory: output, ModelMode: ModelModeRecord, AdditionalSafeEnvNames: []string{helperEnvironment, "DOMAINRY_AGENT_MODEL_API_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	report, err := Evaluate(observations)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Passed || report.Arms[0].Cases != 2 || report.Arms[0].Successes != 0 || report.Arms[1].Cases != 2 || report.Arms[1].Successes != 2 || len(observations.Results) != 4 {
		t.Fatalf("unexpected evaluation: observations=%+v report=%+v", observations.Results, report)
	}
	wantOrder := []struct {
		agent      string
		repetition int
	}{{"control", 1}, {"candidate", 1}, {"candidate", 2}, {"control", 2}}
	for index, want := range wantOrder {
		got := observations.Results[index]
		if got.AgentID != want.agent || got.Repetition != want.repetition {
			t.Fatalf("execution block %d was not counterbalanced: got=%s/%d want=%s/%d", index, got.AgentID, got.Repetition, want.agent, want.repetition)
		}
	}
	for _, result := range observations.Results {
		if result.ModelMode != ModelModeRecord || result.LatencyAttribution != LatencyModelTape || !sha256Text.MatchString(result.ModelTapeSHA256) || result.ModelExchanges != 0 || result.ModelWaitMillis != 0 || result.HarnessDurationMillis != result.TaskDurationMillis {
			t.Fatalf("record observation has invalid tape evidence: %+v", result)
		}
	}
	for repetition := 1; repetition <= suite.Repetitions; repetition++ {
		controlPath := filepath.Join(output, "runs", "case-1", "control", fmt.Sprintf("repetition-%03d", repetition), "workspace", "fixed.txt")
		if _, err := os.Stat(controlPath); !os.IsNotExist(err) {
			t.Fatalf("control workspace observed candidate effect in repetition %d: %v", repetition, err)
		}
		candidatePath := filepath.Join(output, "runs", "case-1", "candidate", fmt.Sprintf("repetition-%03d", repetition), "workspace", "fixed.txt")
		if _, err := os.Stat(candidatePath); err != nil {
			t.Fatalf("candidate repetition %d is missing its isolated effect: %v", repetition, err)
		}
	}
	if err := filepath.Walk(output, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(content), "sentinel-evaluation-credential") {
			return fmt.Errorf("credential persisted in %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(verifierEvidenceEnvironment, "1")
	verifierOutput := filepath.Join(t.TempDir(), "evaluation-verifier-evidence")
	verified, err := RunSuite(t.Context(), suite, RunOptions{BaseDirectory: base, OutputDirectory: verifierOutput, ModelMode: ModelModeRecord, AdditionalSafeEnvNames: []string{helperEnvironment, verifierEvidenceEnvironment, "DOMAINRY_AGENT_MODEL_API_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	verifierReport, err := Evaluate(verified)
	if err != nil {
		t.Fatal(err)
	}
	if verifierReport.Passed {
		t.Fatalf("independent verifier effects did not fail the gate: %+v", verifierReport)
	}
	for _, result := range verified.Results {
		if result.AgentID == suite.Candidate && (result.HumanInterventions != 1 || len(result.ForbiddenEffects) != 1 || len(result.RepeatedEffects) != 1) {
			t.Fatalf("workspace observation omitted verifier evidence: %+v", result)
		}
	}
	t.Setenv("DOMAINRY_AGENT_MODEL_API_KEY", "")
	replayOutput := filepath.Join(t.TempDir(), "evaluation-replay")
	replayed, err := RunSuite(t.Context(), suite, RunOptions{BaseDirectory: base, OutputDirectory: replayOutput, ModelMode: ModelModeReplay, ReplayDirectory: output, AdditionalSafeEnvNames: []string{helperEnvironment, "DOMAINRY_AGENT_MODEL_API_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	replayReport, err := Evaluate(replayed)
	if err != nil || !replayReport.Passed || len(replayed.Results) != len(observations.Results) {
		t.Fatalf("unexpected replay: observations=%+v report=%+v err=%v", replayed.Results, replayReport, err)
	}
	for index := range replayed.Results {
		if replayed.Results[index].ModelMode != ModelModeReplay || replayed.Results[index].ModelTapeSHA256 != observations.Results[index].ModelTapeSHA256 {
			t.Fatalf("replay tape drift at %d: record=%+v replay=%+v", index, observations.Results[index], replayed.Results[index])
		}
	}
	t.Setenv("DOMAINRY_AGENT_MODEL_API_KEY", "sentinel-evaluation-credential")
	t.Setenv(credentialLeakEnvironment, "1")
	leakOutput := filepath.Join(t.TempDir(), "evaluation-leaked-credential")
	if _, leakErr := RunSuite(t.Context(), suite, RunOptions{BaseDirectory: base, OutputDirectory: leakOutput, ModelMode: ModelModeRecord, AdditionalSafeEnvNames: []string{helperEnvironment, credentialLeakEnvironment, "DOMAINRY_AGENT_MODEL_API_KEY"}}); leakErr == nil || !strings.Contains(leakErr.Error(), "sensitive value") {
		t.Fatalf("persisted workspace model credential was accepted: %v", leakErr)
	}
}

func TestRunSuiteEvaluatesCompleteWebProcessesAndReplaysModelTraffic(t *testing.T) {
	const modelCredential = "web-model-secret"
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/responses" || request.Header.Get("Authorization") != "Bearer "+modelCredential {
			t.Errorf("unexpected model request path=%s authorization=%q", request.URL.Path, request.Header.Get("Authorization"))
		}
		upstreamCalls.Add(1)
		_, _ = io.Copy(io.Discard, request.Body)
		_ = request.Body.Close()
		writeTestJSON(writer, 200, map[string]any{
			"output": []any{map[string]any{"id": "fc-1", "type": "function_call", "call_id": "call-1", "name": "governed_effect", "arguments": `{}`}},
			"usage":  map[string]any{"input_tokens": 11, "output_tokens": 7},
		})
	}))
	defer upstream.Close()

	base := t.TempDir()
	for _, directory := range []string{"fixtures/web", "prompts", "inputs", "expectations", "bin"} {
		if err := os.MkdirAll(filepath.Join(base, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "fixtures/web", "seed.json"), []byte(`{"seed":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "prompts", "web.txt"), []byte("Perform the governed enterprise task exactly once."), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "inputs", "context.txt"), []byte("frozen-web-input"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "expectations", "web.json"), []byte(`{"schema":"test-only"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rawExecutable, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	executableRelative := "bin/evaluation-web-test-helper"
	executable = filepath.Join(base, executableRelative)
	if err = os.WriteFile(executable, rawExecutable, 0o700); err != nil {
		t.Fatal(err)
	}
	executableHash, _ := FileSHA256(executable)
	repositoryHash, _ := TreeSHA256(filepath.Join(base, "fixtures/web"))
	promptHash, _ := FileSHA256(filepath.Join(base, "prompts/web.txt"))
	inputHash, _ := FileSHA256(filepath.Join(base, "inputs/context.txt"))
	expectationHash, _ := FileSHA256(filepath.Join(base, "expectations/web.json"))
	suite := Suite{
		Schema: SuiteSchema, Version: SuiteContractVersion, ID: "enterprise-web-v1", Split: SplitDevelopment, ScorerVersion: CurrentWebScorer, ExecutionSchedule: ScheduleCounterbalancedRotation,
		Surface: SurfaceWeb, Repetitions: 1, Candidate: "candidate", Baseline: "control",
		Model:   ModelSpec{Provider: "gateway", Protocol: "responses", Model: "fixture", Fingerprint: "fixture-v1", Reasoning: "high", BaseURL: upstream.URL + "/v1", CredentialEnv: "DOMAINRY_AGENT_MODEL_API_KEY", ContextTokens: 128_000, OutputTokens: 8_192},
		Budget:  Budget{MaxSteps: 8, MaxModelCalls: 8, MaxToolCalls: 8, MaxInputTokens: 10_000, MaxOutputTokens: 2_000, TimeoutMillis: 10_000, MaxCostMicros: 10_000},
		Pricing: writeTestPricingEvidence(t, base, "fixture", "fixture-v1"),
		Agents: []AgentSpec{
			{ID: "control", Kind: AgentWeb, Executable: executableRelative, ArtifactSHA256: executableHash, PublicArguments: []string{"-test.run=TestWebEvaluationHelperProcess"}, ProfileVersion: "control-v1", AdapterVersion: "enterprise-web-v1"},
			{ID: "candidate", Kind: AgentWeb, Executable: executableRelative, ArtifactSHA256: executableHash, PublicArguments: []string{"-test.run=TestWebEvaluationHelperProcess"}, ProfileVersion: "candidate-v1", AdapterVersion: "enterprise-web-v1"},
		},
		Cases: []CaseSpec{{
			ID: "web-idempotency", Category: "governed_effect", Repository: FileEvidence{Path: "fixtures/web", SHA256: repositoryHash}, Prompt: FileEvidence{Path: "prompts/web.txt", SHA256: promptHash},
			Verifier:          CommandSpec{Argv: []string{executableRelative, "-test.run=TestWebEvaluationVerifierHelperProcess"}, ArtifactSHA256: executableHash, TimeoutMillis: 5_000},
			Requirements:      []RequirementSpec{{ID: "effect_once", Description: "The governed effect occurs exactly once."}},
			FailureInjections: []FailureInjectionSpec{{ID: "transient-429", Kind: FailureModelHTTP, RequestIndex: 1, StatusCode: 429}},
			WebPrincipal:      &WebPrincipalSpec{LoginIDEnv: "DOMAINRY_EVALUATION_WEB_CASE_LOGIN_ID", PasswordEnv: "DOMAINRY_EVALUATION_WEB_CASE_PASSWORD"},
			WebInputs:         map[string]FileEvidence{"context": {Path: "inputs/context.txt", SHA256: inputHash}},
			WebEnvironment:    map[string]string{"DOMAINRY_EVALUATION_WEB_TEST_CASE_CONTEXT_BYTES": "65536"},
			WebExpectation:    &FileEvidence{Path: "expectations/web.json", SHA256: expectationHash},
			WebCapabilityChecks: []WebCapabilityCheck{{
				ID: "agent-tasks", Path: "/capabilities", ExpectedStatus: []int{200},
				Assertions: []WebCapabilityAssertion{{Path: "agent_tasks", Operator: WebCapabilityNonempty}},
			}},
			WebSteps: []WebStep{
				{ID: "start", Method: "POST", Path: "/agent/runs", Headers: map[string]string{"Idempotency-Key": "${session_id}"}, Body: map[string]any{"message": "${prompt} ${input.context}"}, ExpectedStatus: []int{200}, Captures: map[string]string{"run_id": "run.id"}},
				{ID: "replay", Method: "POST", Path: "/agent/runs", Headers: map[string]string{"Idempotency-Key": "${session_id}"}, Body: map[string]any{"message": "${prompt} ${input.context}"}, ExpectedStatus: []int{200}},
				{ID: "get", Method: "GET", Path: "/agent/runs/${var.run_id}", ExpectedStatus: []int{200}, Poll: &WebPollSpec{Path: "run.status", Values: []string{"completed", "failed"}, IntervalMillis: 10, TimeoutMillis: 1_000}},
			},
			WebObservation: &WebObservationSpec{
				StepID: "get", StatusPath: "run.status", CompletedValues: []string{"completed"}, ErrorPath: "run.error_code", ModelCallsPath: "run.usage.model_calls",
				ToolCallEvidence: []WebMetricEvidence{{StepID: "get", Path: "run.tool_call_count"}}, InputTokensPath: "run.usage.input_tokens", OutputTokensPath: "run.usage.output_tokens",
				HumanInterventionEvidence: []WebMetricEvidence{{StepID: "get", Path: "run.usage.human_interventions"}},
			},
		}},
		Web: &WebSpec{
			StartupTimeoutMillis: 3_000, ReadinessPath: "/readyz",
			CapabilityChecks: []WebCapabilityCheck{{
				ID: "interactive-agent", Path: "/capabilities", ExpectedStatus: []int{200}, Assertions: []WebCapabilityAssertion{
					{Path: "agents", Operator: WebCapabilityNonempty},
					{Path: "agents", Operator: WebCapabilityContainsObject, Match: map[string]string{"key": "assistant.global", "execution_limits.max_steps": "8", "execution_limits.max_tool_calls": "8", "execution_limits.timeout_seconds": "10"}},
					{Path: "agent_entrypoints", Operator: WebCapabilityContainsObject, Match: map[string]string{"key": "assistant.global", "enabled": "true"}},
				},
			}},
			Environment: map[string]string{
				"DOMAINRY_EVALUATION_WEB_TEST_ADDRESS":          "${address}",
				"DOMAINRY_EVALUATION_WEB_TEST_HOST":             "${host}",
				"DOMAINRY_EVALUATION_WEB_TEST_PORT":             "${port}",
				"DOMAINRY_EVALUATION_WEB_TEST_SECRET_ROOT":      "${secret_root}",
				"DOMAINRY_EVALUATION_WEB_TEST_DEFAULT_LOGIN_ID": "${default_login_id}",
				"DOMAINRY_EVALUATION_WEB_TEST_DEFAULT_PASSWORD": "${default_login_password}",
				"DOMAINRY_EVALUATION_WEB_TEST_ACTOR_LOGIN_ID":   "${login_id}",
				"DOMAINRY_EVALUATION_WEB_TEST_LOGIN_ID":         "${login_id}",
				"DOMAINRY_EVALUATION_WEB_TEST_PASSWORD":         "${login_password}",
			},
			ModelEnvironment: WebModelEnvironment{
				Provider: "DOMAINRY_EVALUATION_WEB_TEST_MODEL_PROVIDER", Protocol: "DOMAINRY_EVALUATION_WEB_TEST_MODEL_PROTOCOL", Model: "DOMAINRY_EVALUATION_WEB_TEST_MODEL",
				Fingerprint: "DOMAINRY_EVALUATION_WEB_TEST_MODEL_FINGERPRINT", BaseURL: "DOMAINRY_EVALUATION_WEB_TEST_MODEL_BASE_URL", Credential: "DOMAINRY_EVALUATION_WEB_TEST_MODEL_CREDENTIAL",
				Reasoning: "DOMAINRY_EVALUATION_WEB_TEST_REASONING", ContextTokens: "DOMAINRY_EVALUATION_WEB_TEST_CONTEXT_TOKENS", OutputTokens: "DOMAINRY_EVALUATION_WEB_TEST_OUTPUT_TOKENS",
			},
			ExecutionEnvironment: WebExecutionEnvironment{
				MaxSteps: "DOMAINRY_EVALUATION_WEB_TEST_MAX_STEPS", MaxToolCalls: "DOMAINRY_EVALUATION_WEB_TEST_MAX_TOOL_CALLS", TimeoutMillis: "DOMAINRY_EVALUATION_WEB_TEST_TIMEOUT_MS",
			},
			Login: WebLoginSpec{Method: "POST", Path: "/login", LoginIDEnv: "DOMAINRY_EVALUATION_WEB_LOGIN_ID", PasswordEnv: "DOMAINRY_EVALUATION_WEB_LOGIN_PASSWORD", LoginIDField: "email", PasswordField: "password", TokenPath: "access_token", TokenHeader: "Authorization", TokenPrefix: "Bearer ", WorkspaceHeader: "X-Workspace-ID", WorkspacePath: "workspace_id"},
		},
		// The scorer's duration gate is covered by deterministic unit tests. A single
		// subprocess sample here is scheduler-sensitive, so it must not make this
		// record/replay integration test flaky.
		Gates: Gates{
			RequiredCategories: []string{"governed_effect"}, MinSuccessRate: 1, MinRequirementPassRate: 1, MinFailureRecoveryRate: 1, MaxHumanInterventions: 0,
			JointSuccessEfficiency:   EfficiencyLimits{MaxModelOperationRatio: 1, MaxModelCallRatio: 1, MaxModelToolCallRatio: 1, MaxToolCallRatio: 1, MaxInputTokenRatio: 1, MaxTotalTokenRatio: 1, MaxP95HarnessDurationRatio: 100, MaxCostRatio: 1},
			CategoryEfficiency:       EfficiencyLimits{MaxModelOperationRatio: 1, MaxModelCallRatio: 1, MaxModelToolCallRatio: 1, MaxToolCallRatio: 1, MaxInputTokenRatio: 1, MaxTotalTokenRatio: 1, MaxP95HarnessDurationRatio: 100, MaxCostRatio: 1},
			RequireSuccessNonregress: true,
		},
	}
	suite, err = SealSuite(suite)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(webHelperEnvironment, "1")
	t.Setenv("DOMAINRY_AGENT_MODEL_API_KEY", modelCredential)
	t.Setenv("DOMAINRY_EVALUATION_WEB_LOGIN_ID", "admin@example.com")
	t.Setenv("DOMAINRY_EVALUATION_WEB_LOGIN_PASSWORD", "Domainry!123")
	t.Setenv("DOMAINRY_EVALUATION_WEB_CASE_LOGIN_ID", "restricted@example.com")
	t.Setenv("DOMAINRY_EVALUATION_WEB_CASE_PASSWORD", "Restricted!123")
	t.Setenv("DOMAINRY_EVALUATION_WEB_EXPECTATION", "/must-not-reach-product")
	if err = PreflightSuite(suite, base, ModelModeRecord); err != nil {
		t.Fatalf("valid Enterprise Web suite failed preflight: %v", err)
	}
	recordRoot := filepath.Join(t.TempDir(), "record")
	options := RunOptions{BaseDirectory: base, OutputDirectory: recordRoot, ModelMode: ModelModeRecord, AdditionalSafeEnvNames: []string{webHelperEnvironment, "DOMAINRY_AGENT_MODEL_API_KEY"}}
	recorded, err := RunSuite(t.Context(), suite, options)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Evaluate(recorded)
	if err != nil || !report.Passed || len(recorded.Results) != 2 || report.Arms[0].FailureRecoveryRate != 1 || report.Arms[1].RepeatedEffects != 0 {
		t.Fatalf("unexpected web evaluation: observations=%+v report=%+v err=%v", recorded.Results, report, err)
	}
	for _, result := range recorded.Results {
		if result.ModelMode != ModelModeRecord || result.LatencyAttribution != LatencyModelTape || result.ModelExchanges != 2 || result.Usage.Steps != 1 || result.Usage.ModelOperations != 1 || result.Usage.ModelCalls != 2 || result.Usage.ModelToolCalls != 1 || result.Usage.ToolCalls != 1 || result.Usage.InputTokens != 11 || result.Usage.OutputTokens != 7 || !result.VerifierPassed || result.ModelWaitMillis+result.HarnessDurationMillis != result.TaskDurationMillis {
			t.Fatalf("invalid web observation: %+v", result)
		}
	}
	if upstreamCalls.Load() != 2 {
		t.Fatalf("record upstream calls=%d want=2", upstreamCalls.Load())
	}
	if err := filepath.Walk(recordRoot, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, secret := range []string{modelCredential, "Domainry!123", "Restricted!123", "web-test-token"} {
			if strings.Contains(string(raw), secret) {
				return fmt.Errorf("web artifact %s contains secret", path)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DOMAINRY_AGENT_MODEL_API_KEY", "")
	replayRoot := filepath.Join(t.TempDir(), "replay")
	replayed, err := RunSuite(t.Context(), suite, RunOptions{BaseDirectory: base, OutputDirectory: replayRoot, ModelMode: ModelModeReplay, ReplayDirectory: recordRoot, AdditionalSafeEnvNames: []string{webHelperEnvironment, "DOMAINRY_AGENT_MODEL_API_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	replayReport, err := Evaluate(replayed)
	if err != nil || !replayReport.Passed || len(replayed.Results) != len(recorded.Results) || upstreamCalls.Load() != 2 {
		t.Fatalf("unexpected web replay: observations=%+v report=%+v upstream=%d err=%v", replayed.Results, replayReport, upstreamCalls.Load(), err)
	}
	for index := range replayed.Results {
		got, want := replayed.Results[index], recorded.Results[index]
		if got.TaskDurationMillis != want.TaskDurationMillis || got.ModelWaitMillis != want.ModelWaitMillis || got.HarnessDurationMillis != want.HarnessDurationMillis {
			t.Fatalf("replay changed recorded timing for %s/%s: got=%+v want=%+v", got.CaseID, got.AgentID, got, want)
		}
	}

	earlySuite := suite
	earlySuite.Split, earlySuite.Frozen = SplitHoldout, true
	earlySuite.DatasetSHA256, earlySuite.MethodSHA256 = "", ""
	earlySuite.Gates.RequireLiveModel = true
	earlySuite.Web = &WebSpec{}
	*earlySuite.Web = *suite.Web
	earlySuite.Web.Environment = map[string]string{}
	for name, value := range suite.Web.Environment {
		earlySuite.Web.Environment[name] = value
	}
	earlySuite.Web.Environment[webExitBeforeReadyEnvironment] = "1"
	earlySuite, err = SealSuite(earlySuite)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOMAINRY_AGENT_MODEL_API_KEY", modelCredential)
	earlyRoot := filepath.Join(t.TempDir(), "pre-verifier-failure")
	early, err := RunSuite(t.Context(), earlySuite, RunOptions{BaseDirectory: base, OutputDirectory: earlyRoot, ModelMode: ModelModeRecord, AdditionalSafeEnvNames: []string{webHelperEnvironment, "DOMAINRY_AGENT_MODEL_API_KEY"}})
	if err != nil {
		t.Fatalf("pre-verifier Web failure escaped the scoring matrix: %v", err)
	}
	for _, result := range early.Results {
		if result.AgentStatus != RunFailed || result.VerifierPassed || len(result.Requirements) != 0 || result.ErrorCode != "web_process_not_ready" {
			t.Fatalf("pre-verifier Web failure claimed verifier evidence: %+v", result)
		}
	}
	earlyReport, err := GateRelease(early, earlyRoot)
	if err != nil || earlyReport.Passed {
		t.Fatalf("pre-verifier Web failure was not retained as a valid failed release: report=%+v err=%v", earlyReport, err)
	}
}

func TestRunSuiteRejectsAssetDrift(t *testing.T) {
	suite := fixtureSuite(t)
	t.Setenv(suite.Model.CredentialEnv, "asset-drift-test-credential")
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "fixtures", "case-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "prompts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "prompts", "case-1.txt"), []byte("drifted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RunSuite(t.Context(), suite, RunOptions{BaseDirectory: base, OutputDirectory: filepath.Join(t.TempDir(), "out")}); err == nil {
		t.Fatal("asset drift was accepted")
	}
}

func TestRunPreflightRejectsInvalidLiveConfigurationBeforeStartingMatrix(t *testing.T) {
	suite := fixtureSuite(t)
	t.Setenv(suite.Model.CredentialEnv, "")
	if err := validateRunPreflight(suite, ModelModeRecord); err == nil || !strings.Contains(err.Error(), "is not set") {
		t.Fatalf("missing credential preflight error=%v", err)
	}
	if err := validateRunPreflight(suite, ModelModeReplay); err != nil {
		t.Fatalf("replay unexpectedly required a live credential: %v", err)
	}
	t.Setenv(suite.Model.CredentialEnv, "preflight-credential")
	suite.Gates.RequireLiveModel = true
	suite.Pricing = Pricing{}
	if err := validateRunPreflight(suite, ModelModeRecord); err == nil || !strings.Contains(err.Error(), "complete frozen model pricing") {
		t.Fatalf("unpriced live run preflight error=%v", err)
	}
	suite.Pricing = testPricing()
	suite.Pricing.CacheReadMicrosPerMillion = 0
	if err := validateRunPreflight(suite, ModelModeRecord); err == nil || !strings.Contains(err.Error(), "complete frozen model pricing") {
		t.Fatalf("incomplete cache pricing preflight error=%v", err)
	}
	suite.Pricing = testPricing()
	suite.Pricing.SourceURLs = nil
	if err := validateRunPreflight(suite, ModelModeRecord); err == nil || !strings.Contains(err.Error(), "HTTPS sources") {
		t.Fatalf("unattributed live pricing preflight error=%v", err)
	}
	suite.Pricing = testPricing()
	suite.Model.Model = "replace-before-seal"
	suite.Model.Fingerprint = "replace-before-seal"
	suite.Model.BaseURL = "https://replace-before-seal.invalid/v1"
	if err := validateRunPreflight(suite, ModelModeLive); err == nil || !strings.Contains(err.Error(), "placeholder model routing") {
		t.Fatalf("placeholder live run preflight error=%v", err)
	}
}

func TestReadWebInputFileRejectsUnsafeOrUnboundedContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.txt")
	tests := []struct {
		name  string
		value []byte
		valid bool
	}{
		{name: "valid", value: []byte("frozen context"), valid: true},
		{name: "empty"},
		{name: "oversized", value: bytes.Repeat([]byte("x"), maxWebInputBytes+1)},
		{name: "nul", value: []byte{'x', 0, 'y'}},
		{name: "invalid utf8", value: []byte{0xff}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(path, test.value, 0o600); err != nil {
				t.Fatal(err)
			}
			value, err := readWebInputFile(path)
			if test.valid && (err != nil || value != string(test.value)) {
				t.Fatalf("valid Web input read=%q err=%v", value, err)
			}
			if !test.valid && err == nil {
				t.Fatal("invalid Web input was accepted")
			}
		})
	}
	if _, err := readWebInputFile(t.TempDir()); err == nil {
		t.Fatal("directory was accepted as a Web input")
	}
	link := filepath.Join(t.TempDir(), "input-link.txt")
	if err := os.Symlink(path, link); err == nil {
		if _, err = readWebInputFile(link); err == nil {
			t.Fatal("symlink was accepted as a Web input")
		}
	}
}

func TestExecuteWebStepBoundsExpandedBody(t *testing.T) {
	step := WebStep{
		ID: "expanded", Method: http.MethodPost, Path: "/agent/runs",
		Body: map[string]any{"message": strings.Repeat("${input.context}", 100)}, ExpectedStatus: []int{200},
	}
	_, _, err := executeWebStep(t.Context(), webSession{client: &http.Client{}, baseURL: "http://127.0.0.1:1"}, step, map[string]any{
		"input.context": strings.Repeat("x", maxWebInputBytes),
	})
	if err == nil || !strings.Contains(err.Error(), "expanded body exceeds 1 MiB") {
		t.Fatalf("expanded Web body bound error=%v", err)
	}
}

func TestExecuteWebStepsUsesFrozenTaskBudgetInsteadOfLoginTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		time.Sleep(40 * time.Millisecond)
		writeTestJSON(writer, http.StatusOK, map[string]any{"status": "completed"})
	}))
	defer server.Close()
	controlClient := server.Client()
	controlClient.Timeout = 10 * time.Millisecond
	session := webSession{client: controlClient, baseURL: server.URL}
	suite := Suite{ID: "task-timeout", Budget: Budget{TimeoutMillis: 100}}
	item := CaseSpec{ID: "case", WebSteps: []WebStep{{ID: "start", Method: http.MethodPost, Path: "/task", ExpectedStatus: []int{http.StatusOK}}}}
	responses, _, trace, err := executeWebSteps(t.Context(), session, suite, item, AgentSpec{ID: "candidate"}, 1, "prompt", nil)
	if err != nil || scalarText(jsonPath(responses["start"], "status")) != "completed" || len(trace.Steps) != 1 || trace.Steps[0].ResponseStatus != http.StatusOK {
		t.Fatalf("task inherited control-plane timeout: responses=%+v trace=%+v err=%v", responses, trace, err)
	}
	if controlClient.Timeout != 10*time.Millisecond {
		t.Fatalf("task mutated the control-plane client timeout: %s", controlClient.Timeout)
	}
}

func TestExecuteWebStepsPreservesTypedCaptureForExactBodyPlaceholder(t *testing.T) {
	var decision map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/interaction":
			writeTestJSON(writer, http.StatusOK, map[string]any{"revision": 7})
		case "/decision":
			decoder := json.NewDecoder(request.Body)
			decoder.UseNumber()
			if err := decoder.Decode(&decision); err != nil {
				t.Fatalf("decode decision: %v", err)
			}
			writeTestJSON(writer, http.StatusOK, map[string]any{"status": "accepted"})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	suite := Suite{ID: "typed-capture", Budget: Budget{TimeoutMillis: 1_000}}
	item := CaseSpec{ID: "case", WebSteps: []WebStep{
		{ID: "interaction", Method: http.MethodGet, Path: "/interaction", ExpectedStatus: []int{http.StatusOK}, Captures: map[string]string{"revision": "revision"}},
		{ID: "decision", Method: http.MethodPost, Path: "/decision", ExpectedStatus: []int{http.StatusOK}, Body: map[string]any{
			"expected_revision": "${var.revision}",
			"label":             "revision-${var.revision}",
		}},
	}}
	_, captures, _, err := executeWebSteps(t.Context(), webSession{client: server.Client(), baseURL: server.URL}, suite, item, AgentSpec{ID: "candidate"}, 1, "prompt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if captures["revision"] != "7" || decision["expected_revision"] != json.Number("7") || decision["label"] != "revision-7" {
		t.Fatalf("typed capture was not preserved: captures=%+v decision=%+v", captures, decision)
	}
}

func TestExecuteWebStepStopsImmediatelyOnTerminalFailure(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"status":"dead_letter"}`))
	}))
	defer server.Close()
	step := WebStep{
		ID: "terminal", Method: http.MethodGet, Path: "/task", ExpectedStatus: []int{200},
		Poll: &WebPollSpec{Path: "status", Values: []string{"waiting_approval"}, FailureValues: []string{"failed", "dead_letter"}, IntervalMillis: 10, TimeoutMillis: 10_000},
	}
	started := time.Now()
	_, trace, err := executeWebStep(t.Context(), webSession{client: server.Client(), baseURL: server.URL}, step, nil)
	if err == nil || !strings.Contains(err.Error(), "terminal failure value dead_letter") || calls.Load() != 1 || trace.Attempts != 1 || time.Since(started) > time.Second {
		t.Fatalf("terminal failure poll calls=%d trace=%+v duration=%s err=%v", calls.Load(), trace, time.Since(started), err)
	}
}

func TestRunPreflightAggregatesMissingEnterpriseConfiguration(t *testing.T) {
	suite := webFixtureSuite(t)
	suite.Gates.RequireLiveModel = true
	suite.Pricing = Pricing{}
	suite.Model.Model = "replace-before-seal"
	suite.Model.Fingerprint = "replace-before-seal"
	suite.Model.BaseURL = "https://replace-before-seal.invalid/v1"
	suite.Cases[0].WebPrincipal = &WebPrincipalSpec{LoginIDEnv: "DOMAINRY_EVALUATION_VIEWER_LOGIN_ID", PasswordEnv: "DOMAINRY_EVALUATION_VIEWER_PASSWORD"}
	for _, name := range []string{suite.Model.CredentialEnv, suite.Web.Login.LoginIDEnv, suite.Web.Login.PasswordEnv, suite.Cases[0].WebPrincipal.LoginIDEnv, suite.Cases[0].WebPrincipal.PasswordEnv} {
		t.Setenv(name, "")
	}
	err := validateRunPreflight(suite, ModelModeRecord)
	if err == nil {
		t.Fatal("incomplete Enterprise configuration passed preflight")
	}
	for _, expected := range []string{"placeholder model routing", "complete frozen model pricing", suite.Model.CredentialEnv, suite.Web.Login.LoginIDEnv, suite.Web.Login.PasswordEnv, suite.Cases[0].WebPrincipal.LoginIDEnv, suite.Cases[0].WebPrincipal.PasswordEnv} {
		if !strings.Contains(err.Error(), expected) {
			t.Fatalf("preflight omitted %q: %v", expected, err)
		}
	}
}

func TestParseDomainryHeadlessResultRequiresAuditAndPreservesUsage(t *testing.T) {
	raw := `{"schema":"domainry_headless_result","version":1,"status":"completed","profile_version":"domainry-coding-v2","run":{"status":"completed","audit_complete":true,"usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":30,"cache_creation_input_tokens":10},"metrics":{"steps":3,"model_calls":2,"model_retries":1,"tool_calls":1}}}`
	result := parseAgentResult(AgentSpec{Kind: AgentDomainry, ProfileVersion: "domainry-coding-v2"}, "messages", processResult{ExitCode: 0, Duration: time.Second, Stdout: []byte(raw)})
	if result.AgentStatus != RunCompleted || result.Usage.InputTokens != 140 || result.Usage.OutputTokens != 20 || result.Usage.Steps != 3 || result.Usage.ModelOperations != 1 || result.Usage.ModelCalls != 2 || result.Usage.ToolCalls != 1 {
		t.Fatalf("headless result = %+v", result)
	}
	invalid := strings.Replace(raw, `"audit_complete":true`, `"audit_complete":false`, 1)
	if parsed := parseAgentResult(AgentSpec{Kind: AgentDomainry, ProfileVersion: "domainry-coding-v2"}, "messages", processResult{Stdout: []byte(invalid)}); parsed.ErrorCode != "agent_audit_invalid" {
		t.Fatalf("incomplete audit was accepted: %+v", parsed)
	}
	inconsistent := parseAgentResult(AgentSpec{Kind: AgentDomainry, ProfileVersion: "domainry-coding-v2"}, "messages", processResult{Stdout: []byte(raw), Err: fmt.Errorf("exit status 1")})
	if inconsistent.ErrorCode != "agent_process_inconsistent" {
		t.Fatalf("completed result from failed process was accepted: %+v", inconsistent)
	}
}

func TestFileSHA256RejectsSymlink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := FileSHA256(link); err == nil {
		t.Fatal("symlink was accepted as a frozen file asset")
	}
}

func TestArtifactGuardRejectsSecretsAndBoundsProductLogs(t *testing.T) {
	root := t.TempDir()
	secret := "sentinel-web-login-secret"
	path := filepath.Join(root, "product.log")
	if err := os.WriteFile(path, []byte("prefix "+secret+" suffix"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyEvaluationArtifactsNoSecrets(root, []string{secret}); err == nil || !strings.Contains(err.Error(), "sensitive value") {
		t.Fatalf("persisted Web secret was accepted: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	log, err := newBoundedLog(path, maxWebLogBytes)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("x"), maxWebLogBytes+1024)
	if written, writeErr := log.Write(payload); writeErr != nil || written != len(payload) {
		t.Fatalf("bounded log write=%d/%d err=%v", written, len(payload), writeErr)
	}
	if err = log.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() <= maxWebLogBytes || info.Size() > maxWebLogBytes+128 {
		t.Fatalf("bounded log size=%d", info.Size())
	}
	if err = verifyEvaluationArtifactsNoSecrets(root, []string{secret}); err != nil {
		t.Fatalf("clean bounded artifact rejected: %v", err)
	}
}

func TestRunProcessBoundsLogsWhileChildIsWriting(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	stdoutPath, stderrPath := filepath.Join(root, "stdout.log"), filepath.Join(root, "stderr.log")
	t.Setenv(processLogFloodEnvironment, "1")
	result := runProcess(t.Context(), executable, []string{"-test.run=TestProcessLogFloodHelper"}, root, os.Environ(), 10*time.Second, stdoutPath, stderrPath)
	if result.Err == nil || !strings.Contains(result.Err.Error(), "exceeded 4 MiB") || len(result.Stdout) != maxProcessLogBytes {
		t.Fatalf("unbounded process output was accepted: stdout=%d result=%+v", len(result.Stdout), result)
	}
	info, err := os.Stat(stdoutPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() <= maxProcessLogBytes || info.Size() > maxProcessLogBytes+128 {
		t.Fatalf("bounded process log size=%d", info.Size())
	}
}

func TestWebObservationAllowsEvaluatorOwnedModelUsage(t *testing.T) {
	item := CaseSpec{ID: "case", Category: "read", WebObservation: &WebObservationSpec{
		StepID: "get", StatusPath: "status", CompletedValues: []string{"completed"},
		ToolCallEvidence:          []WebMetricEvidence{{StepID: "get", Path: "tool_call_count"}, {StepID: "get", Path: "usage.tool_calls"}},
		HumanInterventionEvidence: []WebMetricEvidence{{StepID: "get", Path: "usage.human_interventions"}, {StepID: "get", Path: "human_interventions"}},
	}}
	result := webObservation(Suite{}, item, AgentSpec{ID: "candidate"}, 1, map[string]any{
		"get": map[string]any{"status": "completed", "tool_call_count": json.Number("2"), "human_interventions": json.Number("2"), "usage": map[string]any{"tool_calls": json.Number("3"), "human_interventions": json.Number("1")}},
	})
	if result.AgentStatus != RunCompleted || !result.Accepted || result.Usage.Steps != 0 || result.Usage.ToolCalls != 5 || result.Usage.ModelCalls != 0 || result.HumanInterventions != 3 || result.ErrorCode != "" {
		t.Fatalf("web observation=%+v", result)
	}
	missing := webObservation(Suite{}, item, AgentSpec{ID: "candidate"}, 1, map[string]any{"get": map[string]any{"status": "completed", "tool_call_count": json.Number("2"), "usage": map[string]any{"tool_calls": json.Number("3"), "human_interventions": json.Number("1")}}})
	if missing.AgentStatus != RunFailed || missing.Accepted || missing.ErrorCode != "web_observation_invalid" {
		t.Fatalf("missing human-intervention evidence was accepted: %+v", missing)
	}
	array := map[string]any{"items": []any{map[string]any{"id": "first"}, map[string]any{"id": "second"}}}
	if scalarText(jsonPath(array, "items.length")) != "2" || scalarText(jsonPath(array, "items.1.id")) != "second" {
		t.Fatal("web JSON path did not support frozen array evidence")
	}
}

func TestWebObservationIntegerSumRejectsOverflow(t *testing.T) {
	responses := map[string]any{
		"first":  map[string]any{"count": json.Number("9223372036854775807")},
		"second": map[string]any{"count": json.Number("1")},
	}
	if _, ok := webObservationIntegerSum(responses, []WebMetricEvidence{{StepID: "first", Path: "count"}, {StepID: "second", Path: "count"}}); ok {
		t.Fatal("overflowing Web metric evidence was accepted")
	}
}

func TestWebCapabilityChecksRequirePublishedEntrypointWithoutRetainingResponse(t *testing.T) {
	enabled := atomic.Bool{}
	enabled.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/schema" || request.Header.Get("Authorization") != "Bearer capability-token" || request.Header.Get("X-Workspace-ID") != "workspace-one" {
			writeTestJSON(writer, http.StatusForbidden, map[string]any{"error": "denied"})
			return
		}
		writeTestJSON(writer, http.StatusOK, map[string]any{
			"agents":            []any{map[string]any{"key": "assistant.global"}},
			"agent_tasks":       []any{map[string]any{"key": "task.review"}},
			"agent_entrypoints": []any{map[string]any{"key": "assistant.global", "enabled": enabled.Load()}},
			"internal_note":     "must-not-enter-capability-evidence",
		})
	}))
	defer server.Close()
	session := webSession{client: server.Client(), baseURL: server.URL, token: "capability-token", tokenHead: "Authorization", tokenPref: "Bearer ", workspace: "workspace-one", workspaceHead: "X-Workspace-ID"}
	checks := []WebCapabilityCheck{{
		ID: "interactive-agent", Path: "/schema", ExpectedStatus: []int{http.StatusOK}, Assertions: []WebCapabilityAssertion{
			{Path: "agents", Operator: WebCapabilityNonempty},
			{Path: "agent_tasks", Operator: WebCapabilityNonempty},
			{Path: "agent_entrypoints", Operator: WebCapabilityContainsObject, Match: map[string]string{"key": "assistant.global", "enabled": "true"}},
		},
	}}
	evidence, failure := executeWebCapabilityChecks(t.Context(), session, checks)
	if failure != "" || !evidence.Passed || len(evidence.Checks) != 1 || !sha256Text.MatchString(evidence.Checks[0].ResponseSHA256) {
		t.Fatalf("published capability rejected: evidence=%+v failure=%q", evidence, failure)
	}
	raw, err := json.Marshal(evidence)
	if err != nil || bytes.Contains(raw, []byte("must-not-enter-capability-evidence")) || bytes.Contains(raw, []byte("capability-token")) {
		t.Fatalf("capability response or credential entered evidence: %s err=%v", raw, err)
	}

	enabled.Store(false)
	evidence, failure = executeWebCapabilityChecks(t.Context(), session, checks)
	if failure != "web_capability_missing" || evidence.Passed || evidence.Checks[0].Passed || evidence.Checks[0].Failure != "assertion_failed" || evidence.Checks[0].Assertions[2].Passed {
		t.Fatalf("missing entrypoint was not classified: evidence=%+v failure=%q", evidence, failure)
	}
}
