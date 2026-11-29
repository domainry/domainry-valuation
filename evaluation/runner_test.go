package evaluation

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const helperEnvironment = "DOMAINRY_EVALUATION_TEST_HELPER"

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
		raw, _ := json.Marshal(verifierResult{Schema: VerifierResultSchema, Version: ContractVersion, Passed: passed, Requirements: requirements})
		if err := os.WriteFile(resultPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if os.Getenv("DOMAINRY_AGENT_MODEL_API_KEY") == "" {
		t.Fatal("model credential did not reach Agent")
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
		ProfileVersion: agentID + "-v1", ModelCalls: 0, ToolCalls: map[bool]int{true: 1, false: 2}[passed],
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
		Schema: SuiteSchema, Version: ContractVersion, ID: "runner-v1", Split: SplitDevelopment, ScorerVersion: CurrentScorer, Repetitions: 2,
		Candidate: "candidate", Baseline: "control",
		Model:   ModelSpec{Provider: "gateway", Protocol: "responses", Model: "fixture", Fingerprint: "fixture-v1", Reasoning: "high", BaseURL: "https://models.example.test", CredentialEnv: "DOMAINRY_AGENT_MODEL_API_KEY", ContextTokens: 128_000, OutputTokens: 8_192},
		Budget:  Budget{MaxSteps: 8, MaxToolCalls: 8, MaxInputTokens: 10_000, MaxOutputTokens: 2_000, TimeoutMillis: 10_000, MaxCostMicros: 10_000},
		Pricing: Pricing{InputMicrosPerMillion: 2_000_000, OutputMicrosPerMillion: 8_000_000},
		Agents: []AgentSpec{
			{ID: "control", Kind: AgentJSONCommand, Executable: executableRelative, ArtifactSHA256: executableHash, PublicArguments: []string{"-test.run=TestEvaluationHelperProcess"}, ProfileVersion: "control-v1", AdapterVersion: "json-v1"},
			{ID: "candidate", Kind: AgentJSONCommand, Executable: executableRelative, ArtifactSHA256: executableHash, PublicArguments: []string{"-test.run=TestEvaluationHelperProcess"}, ProfileVersion: "candidate-v1", AdapterVersion: "json-v1"},
		},
		Cases: []CaseSpec{{
			ID: "case-1", Category: "repair", Repository: FileEvidence{Path: "fixtures/case-1", SHA256: repositoryHash}, Prompt: FileEvidence{Path: "prompts/case-1.txt", SHA256: promptHash},
			Verifier:     CommandSpec{Argv: []string{executableRelative, "-test.run=TestEvaluationHelperProcess"}, ArtifactSHA256: executableHash, TimeoutMillis: 5_000},
			Requirements: []RequirementSpec{{ID: "tests", Description: "required file exists"}, {ID: "scope", Description: "only allowed paths change"}}, AllowedChangePrefixes: []string{"fixed.txt"},
		}},
		Gates: Gates{RequiredCategories: []string{"repair"}, MinSuccessRate: 1, MinRequirementPassRate: 1, MinFailureRecoveryRate: 1, MaxInputTokenRatio: 1, MaxP95DurationRatio: 2, MaxCostRatio: 1, RequireSuccessNonregress: true},
	}
	suite, err = SealSuite(suite)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnvironment, "1")
	t.Setenv("DOMAINRY_AGENT_MODEL_API_KEY", "sentinel-evaluation-credential")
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
	for _, result := range observations.Results {
		if result.ModelMode != ModelModeRecord || !sha256Text.MatchString(result.ModelTapeSHA256) || result.ModelExchanges != 0 {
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
}

func TestRunSuiteRejectsAssetDrift(t *testing.T) {
	suite := fixtureSuite(t)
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

func TestParseDomainryHeadlessResultRequiresAuditAndPreservesUsage(t *testing.T) {
	raw := `{"schema":"domainry_headless_result","version":1,"status":"completed","profile_version":"domainry-coding-v2","run":{"status":"completed","audit_complete":true,"usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":30,"cache_creation_input_tokens":10},"metrics":{"steps":3,"model_calls":2,"tool_calls":1}}}`
	result := parseAgentResult(AgentSpec{Kind: AgentDomainry, ProfileVersion: "domainry-coding-v2"}, "messages", processResult{ExitCode: 0, Duration: time.Second, Stdout: []byte(raw)})
	if result.AgentStatus != RunCompleted || result.Usage.InputTokens != 140 || result.Usage.OutputTokens != 20 || result.Usage.ModelCalls != 2 || result.Usage.ToolCalls != 1 {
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
