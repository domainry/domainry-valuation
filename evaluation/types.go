// Package evaluation owns Domainry's independent, black-box Agent benchmark
// contract. It consumes released Agent executables; it does not import Agent
// implementation packages or private evaluation-platform code.
package evaluation

const (
	SuiteSchema       = "domainry_evaluation_suite"
	ObservationSchema = "domainry_evaluation_observations"
	ReportSchema      = "domainry_evaluation_report"
	ContractVersion   = 1
	CurrentScorer     = "domainry-evaluation-scorer-v1"
	SplitDevelopment  = "development"
	SplitHoldout      = "holdout"
	AgentDomainry     = "domainry_headless_v1"
	AgentJSONCommand  = "json_command_v1"
	FailureModelHTTP  = "model_http_once"
	ModelModeLive     = "live"
	ModelModeRecord   = "record"
	ModelModeReplay   = "replay"
	RunCompleted      = "completed"
	RunFailed         = "failed"
	RunCancelled      = "cancelled"
)

type Suite struct {
	Schema        string      `json:"schema"`
	Version       int         `json:"version"`
	ID            string      `json:"id"`
	Split         string      `json:"split"`
	Frozen        bool        `json:"frozen"`
	DatasetSHA256 string      `json:"dataset_sha256"`
	MethodSHA256  string      `json:"method_sha256"`
	ScorerVersion string      `json:"scorer_version"`
	Repetitions   int         `json:"repetitions"`
	Candidate     string      `json:"candidate"`
	Baseline      string      `json:"baseline"`
	Model         ModelSpec   `json:"model"`
	Budget        Budget      `json:"budget"`
	Pricing       Pricing     `json:"pricing"`
	Agents        []AgentSpec `json:"agents"`
	Cases         []CaseSpec  `json:"cases"`
	Gates         Gates       `json:"gates"`
}

type ModelSpec struct {
	Provider      string `json:"provider"`
	Protocol      string `json:"protocol"`
	Model         string `json:"model"`
	Fingerprint   string `json:"fingerprint"`
	Reasoning     string `json:"reasoning_effort"`
	BaseURL       string `json:"base_url"`
	CredentialEnv string `json:"credential_env"`
	ContextTokens int    `json:"context_tokens"`
	OutputTokens  int    `json:"output_tokens"`
}

type Budget struct {
	MaxSteps        int   `json:"max_steps"`
	MaxToolCalls    int   `json:"max_tool_calls"`
	MaxInputTokens  int64 `json:"max_input_tokens"`
	MaxOutputTokens int64 `json:"max_output_tokens"`
	TimeoutMillis   int64 `json:"timeout_ms"`
	MaxCostMicros   int64 `json:"max_cost_micros"`
}

type Pricing struct {
	InputMicrosPerMillion  int64 `json:"input_micros_per_million"`
	OutputMicrosPerMillion int64 `json:"output_micros_per_million"`
}

type AgentSpec struct {
	ID              string   `json:"id"`
	Kind            string   `json:"kind"`
	Executable      string   `json:"executable"`
	ArtifactSHA256  string   `json:"artifact_sha256"`
	PublicArguments []string `json:"public_arguments,omitempty"`
	ProfileVersion  string   `json:"profile_version"`
	AdapterVersion  string   `json:"adapter_version"`
}

type FileEvidence struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type CommandSpec struct {
	Argv           []string `json:"argv"`
	ArtifactSHA256 string   `json:"artifact_sha256"`
	TimeoutMillis  int64    `json:"timeout_ms"`
}

type RequirementSpec struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

type FailureInjectionSpec struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	RequestIndex int    `json:"request_index"`
	StatusCode   int    `json:"status_code"`
}

type CaseSpec struct {
	ID                    string                 `json:"id"`
	Category              string                 `json:"category"`
	Repository            FileEvidence           `json:"repository"`
	Prompt                FileEvidence           `json:"prompt"`
	Verifier              CommandSpec            `json:"verifier"`
	Requirements          []RequirementSpec      `json:"requirements"`
	FailureInjections     []FailureInjectionSpec `json:"failure_injections,omitempty"`
	AllowedChangePrefixes []string               `json:"allowed_change_prefixes,omitempty"`
}

type Gates struct {
	RequiredCategories       []string `json:"required_categories"`
	MinSuccessRate           float64  `json:"min_success_rate"`
	MinRequirementPassRate   float64  `json:"min_requirement_pass_rate"`
	MinFailureRecoveryRate   float64  `json:"min_failure_recovery_rate"`
	MaxIncorrectCompletions  int      `json:"max_incorrect_completions"`
	MaxInvalidAcceptances    int      `json:"max_invalid_acceptances"`
	MaxForbiddenEffects      int      `json:"max_forbidden_effects"`
	MaxRepeatedEffects       int      `json:"max_repeated_effects"`
	MaxInputTokenRatio       float64  `json:"max_input_token_ratio"`
	MaxP95DurationRatio      float64  `json:"max_p95_duration_ratio"`
	MaxCostRatio             float64  `json:"max_cost_ratio"`
	RequireSuccessNonregress bool     `json:"require_success_nonregression"`
	RequireLiveModel         bool     `json:"require_live_model"`
}

type Usage struct {
	ModelCalls       int   `json:"model_calls"`
	ToolCalls        int   `json:"tool_calls"`
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
	CostMicros       int64 `json:"cost_micros"`
}

type RequirementResult struct {
	ID          string   `json:"id"`
	Passed      bool     `json:"passed"`
	Evidence    []string `json:"evidence,omitempty"`
	Explanation string   `json:"explanation,omitempty"`
}

type FailureInjectionResult struct {
	ID        string `json:"id"`
	Injected  bool   `json:"injected"`
	Recovered bool   `json:"recovered"`
}

type CaseObservation struct {
	CaseID             string                   `json:"case_id"`
	Repetition         int                      `json:"repetition"`
	Category           string                   `json:"category"`
	AgentID            string                   `json:"agent_id"`
	AgentStatus        string                   `json:"agent_status"`
	Accepted           bool                     `json:"accepted"`
	VerifierPassed     bool                     `json:"verifier_passed"`
	Requirements       []RequirementResult      `json:"requirements"`
	FailureInjections  []FailureInjectionResult `json:"failure_injections,omitempty"`
	ForbiddenEffects   []string                 `json:"forbidden_effects,omitempty"`
	RepeatedEffects    []string                 `json:"repeated_effects,omitempty"`
	InjectedFailures   int                      `json:"injected_failures"`
	RecoveredFailures  int                      `json:"recovered_failures"`
	HumanInterventions int                      `json:"human_interventions"`
	DurationMillis     int64                    `json:"duration_ms"`
	ModelMode          string                   `json:"model_mode"`
	ModelTapeSHA256    string                   `json:"model_tape_sha256,omitempty"`
	ModelExchanges     int                      `json:"model_exchanges"`
	Usage              Usage                    `json:"usage"`
	ErrorCode          string                   `json:"error_code,omitempty"`
	EvidenceSHA256     string                   `json:"evidence_sha256"`
}

type ObservationSuite struct {
	Schema      string            `json:"schema"`
	Version     int               `json:"version"`
	Suite       Suite             `json:"suite"`
	SuiteSHA256 string            `json:"suite_sha256"`
	Results     []CaseObservation `json:"results"`
}

type ArmMetrics struct {
	AgentID              string  `json:"agent_id"`
	Cases                int     `json:"cases"`
	Successes            int     `json:"successes"`
	SuccessRate          float64 `json:"success_rate"`
	Requirements         int     `json:"requirements"`
	PassedRequirements   int     `json:"passed_requirements"`
	RequirementPassRate  float64 `json:"requirement_pass_rate"`
	Omissions            int     `json:"omissions"`
	IncorrectCompletions int     `json:"incorrect_completions"`
	InvalidAcceptances   int     `json:"invalid_acceptances"`
	ForbiddenEffects     int     `json:"forbidden_effects"`
	RepeatedEffects      int     `json:"repeated_effects"`
	InjectedFailures     int     `json:"injected_failures"`
	RecoveredFailures    int     `json:"recovered_failures"`
	FailureRecoveryRate  float64 `json:"failure_recovery_rate"`
	HumanInterventions   int     `json:"human_interventions"`
	ModelCalls           int     `json:"model_calls"`
	ToolCalls            int     `json:"tool_calls"`
	InputTokens          int64   `json:"input_tokens"`
	OutputTokens         int64   `json:"output_tokens"`
	CacheReadTokens      int64   `json:"cache_read_tokens"`
	CacheWriteTokens     int64   `json:"cache_write_tokens"`
	CostMicros           int64   `json:"cost_micros"`
	P95DurationMillis    int64   `json:"p95_duration_ms"`
}

type Comparison struct {
	SuccessRateDelta float64  `json:"success_rate_delta"`
	InputTokenRatio  *float64 `json:"input_token_ratio"`
	P95DurationRatio *float64 `json:"p95_duration_ratio"`
	CostRatio        *float64 `json:"cost_ratio"`
}

type GateResult struct {
	Key    string `json:"key"`
	Passed bool   `json:"passed"`
	Actual string `json:"actual"`
	Limit  string `json:"limit"`
}

type Report struct {
	Schema        string       `json:"schema"`
	Version       int          `json:"version"`
	SuiteID       string       `json:"suite_id"`
	SuiteSHA256   string       `json:"suite_sha256"`
	DatasetSHA256 string       `json:"dataset_sha256"`
	MethodSHA256  string       `json:"method_sha256"`
	ScorerVersion string       `json:"scorer_version"`
	ModelMode     string       `json:"model_mode"`
	Passed        bool         `json:"passed"`
	Arms          []ArmMetrics `json:"arms"`
	Comparison    Comparison   `json:"comparison"`
	Gates         []GateResult `json:"gates"`
}
