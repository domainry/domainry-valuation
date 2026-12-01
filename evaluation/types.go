// Package evaluation owns Domainry's independent, black-box Agent benchmark
// contract. It consumes released Agent executables; it does not import Agent
// implementation packages or private evaluation-platform code.
package evaluation

const (
	SuiteSchema                     = "domainry_evaluation_suite"
	ObservationSchema               = "domainry_evaluation_observations"
	ReportSchema                    = "domainry_evaluation_report"
	ContractVersion                 = 1
	SuiteContractVersion            = 4
	ObservationContractVersion      = 3
	ReportContractVersion           = 3
	RunEvidenceContractVersion      = 3
	RunnerContractVersion           = 1
	CurrentScorer                   = "domainry-evaluation-scorer-v22"
	CurrentWebScorer                = "domainry-evaluation-scorer-v26"
	ScheduleCounterbalancedRotation = "counterbalanced_rotation_v1"
	SplitDevelopment                = "development"
	SplitHoldout                    = "holdout"
	SurfaceWorkspace                = "workspace_command_v1"
	SurfaceWeb                      = "enterprise_web_v1"
	AgentDomainry                   = "domainry_headless_v1"
	AgentJSONCommand                = "json_command_v1"
	AgentWeb                        = "enterprise_web_process_v1"
	FailureModelHTTP                = "model_http_once"
	ModelModeLive                   = "live"
	ModelModeRecord                 = "record"
	ModelModeReplay                 = "replay"
	LatencyEndToEndOnly             = "task_end_to_end_only"
	LatencyModelTape                = "model_tape"
	RunCompleted                    = "completed"
	RunFailed                       = "failed"
	RunCancelled                    = "cancelled"
)

type Suite struct {
	Schema            string      `json:"schema"`
	Version           int         `json:"version"`
	ID                string      `json:"id"`
	Split             string      `json:"split"`
	Frozen            bool        `json:"frozen"`
	DatasetSHA256     string      `json:"dataset_sha256"`
	MethodSHA256      string      `json:"method_sha256"`
	ScorerVersion     string      `json:"scorer_version"`
	ExecutionSchedule string      `json:"execution_schedule"`
	Surface           string      `json:"surface"`
	Repetitions       int         `json:"repetitions"`
	Candidate         string      `json:"candidate"`
	Baseline          string      `json:"baseline"`
	Model             ModelSpec   `json:"model"`
	Budget            Budget      `json:"budget"`
	Pricing           Pricing     `json:"pricing"`
	Agents            []AgentSpec `json:"agents"`
	Cases             []CaseSpec  `json:"cases"`
	Web               *WebSpec    `json:"web,omitempty"`
	Gates             Gates       `json:"gates"`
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
	MaxModelCalls   int   `json:"max_model_calls"`
	MaxToolCalls    int   `json:"max_tool_calls"`
	MaxInputTokens  int64 `json:"max_input_tokens"`
	MaxOutputTokens int64 `json:"max_output_tokens"`
	TimeoutMillis   int64 `json:"timeout_ms"`
	MaxCostMicros   int64 `json:"max_cost_micros"`
}

type Pricing struct {
	Currency                   string       `json:"currency"`
	SourceURLs                 []string     `json:"source_urls"`
	EffectiveDate              string       `json:"effective_date"`
	RateBasis                  string       `json:"rate_basis"`
	Derivation                 string       `json:"derivation"`
	Evidence                   FileEvidence `json:"evidence"`
	ZeroPriceDimensions        []string     `json:"zero_price_dimensions,omitempty"`
	InputMicrosPerMillion      int64        `json:"input_micros_per_million"`
	CacheReadMicrosPerMillion  int64        `json:"cache_read_micros_per_million"`
	CacheWriteMicrosPerMillion int64        `json:"cache_write_micros_per_million"`
	OutputMicrosPerMillion     int64        `json:"output_micros_per_million"`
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

// WebSpec describes how the evaluator starts and authenticates one complete
// product process. Values in Environment may use only the evaluator-owned
// placeholders validated by ValidateSuite; credential values never belong in
// the sealed suite.
type WebSpec struct {
	StartupTimeoutMillis int64                   `json:"startup_timeout_ms"`
	ReadinessPath        string                  `json:"readiness_path"`
	Environment          map[string]string       `json:"environment"`
	ModelEnvironment     WebModelEnvironment     `json:"model_environment"`
	ExecutionEnvironment WebExecutionEnvironment `json:"execution_environment"`
	Login                WebLoginSpec            `json:"login"`
	CapabilityChecks     []WebCapabilityCheck    `json:"capability_checks"`
}

// WebCapabilityCheck proves that a logged-in product process publishes the
// Agent surface required by the suite before a benchmark prompt is sent. The
// probe is deliberately read-only; the retained evidence contains hashes and
// assertion outcomes rather than the product response.
type WebCapabilityCheck struct {
	ID             string                   `json:"id"`
	Path           string                   `json:"path"`
	ExpectedStatus []int                    `json:"expected_status"`
	Assertions     []WebCapabilityAssertion `json:"assertions"`
}

const (
	WebCapabilityNonempty       = "nonempty"
	WebCapabilityEquals         = "equals"
	WebCapabilityContainsObject = "contains_object"
)

type WebCapabilityAssertion struct {
	Path     string            `json:"path"`
	Operator string            `json:"operator"`
	Value    string            `json:"value,omitempty"`
	Match    map[string]string `json:"match,omitempty"`
}

type WebModelEnvironment struct {
	Provider      string `json:"provider"`
	Protocol      string `json:"protocol"`
	Model         string `json:"model"`
	Fingerprint   string `json:"fingerprint,omitempty"`
	BaseURL       string `json:"base_url"`
	Credential    string `json:"credential"`
	Reasoning     string `json:"reasoning_effort,omitempty"`
	ContextTokens string `json:"context_tokens,omitempty"`
	OutputTokens  string `json:"output_tokens,omitempty"`
}

// WebExecutionEnvironment binds the frozen evaluator budget to the product
// process. Aggregate token and cost limits remain evaluator-owned because one
// Web case may contain multiple product requests; the product must enforce the
// same per-execution step, tool and timeout ceilings for both comparison arms.
type WebExecutionEnvironment struct {
	MaxSteps      string `json:"max_steps"`
	MaxToolCalls  string `json:"max_tool_calls"`
	TimeoutMillis string `json:"timeout_ms"`
}

type WebLoginSpec struct {
	Method          string `json:"method"`
	Path            string `json:"path"`
	LoginIDEnv      string `json:"login_id_env"`
	PasswordEnv     string `json:"password_env"`
	LoginIDField    string `json:"login_id_field"`
	PasswordField   string `json:"password_field"`
	TokenPath       string `json:"token_path,omitempty"`
	TokenHeader     string `json:"token_header,omitempty"`
	TokenPrefix     string `json:"token_prefix,omitempty"`
	WorkspaceHeader string `json:"workspace_header,omitempty"`
	WorkspacePath   string `json:"workspace_path,omitempty"`
}

// WebPrincipalSpec selects the host-provided login credential for one case.
// The login protocol and response projection remain suite-wide so candidate
// and baseline cannot use different authentication semantics.
type WebPrincipalSpec struct {
	LoginIDEnv  string `json:"login_id_env"`
	PasswordEnv string `json:"password_env"`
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
	ID                    string                  `json:"id"`
	Category              string                  `json:"category"`
	Repository            FileEvidence            `json:"repository"`
	Prompt                FileEvidence            `json:"prompt"`
	Verifier              CommandSpec             `json:"verifier"`
	Requirements          []RequirementSpec       `json:"requirements"`
	FailureInjections     []FailureInjectionSpec  `json:"failure_injections,omitempty"`
	AllowedChangePrefixes []string                `json:"allowed_change_prefixes,omitempty"`
	WebPrincipal          *WebPrincipalSpec       `json:"web_principal,omitempty"`
	WebEnvironment        map[string]string       `json:"web_environment,omitempty"`
	WebInputs             map[string]FileEvidence `json:"web_inputs,omitempty"`
	WebExpectation        *FileEvidence           `json:"web_expectation,omitempty"`
	WebCapabilityChecks   []WebCapabilityCheck    `json:"web_capability_checks,omitempty"`
	WebSteps              []WebStep               `json:"web_steps,omitempty"`
	WebObservation        *WebObservationSpec     `json:"web_observation,omitempty"`
}

type WebStep struct {
	ID             string            `json:"id"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Headers        map[string]string `json:"headers,omitempty"`
	Body           any               `json:"body,omitempty"`
	ExpectedStatus []int             `json:"expected_status"`
	Captures       map[string]string `json:"captures,omitempty"`
	Poll           *WebPollSpec      `json:"poll,omitempty"`
}

type WebPollSpec struct {
	Path           string   `json:"path"`
	Values         []string `json:"values"`
	FailureValues  []string `json:"failure_values,omitempty"`
	IntervalMillis int64    `json:"interval_ms"`
	TimeoutMillis  int64    `json:"timeout_ms"`
}

type WebMetricEvidence struct {
	StepID string `json:"step_id"`
	Path   string `json:"path"`
}

type WebObservationSpec struct {
	StepID                    string              `json:"step_id"`
	StatusPath                string              `json:"status_path"`
	CompletedValues           []string            `json:"completed_values"`
	CancelledValues           []string            `json:"cancelled_values,omitempty"`
	ErrorPath                 string              `json:"error_path,omitempty"`
	ModelCallsPath            string              `json:"model_calls_path,omitempty"`
	ToolCallEvidence          []WebMetricEvidence `json:"tool_call_evidence"`
	InputTokensPath           string              `json:"input_tokens_path,omitempty"`
	OutputTokensPath          string              `json:"output_tokens_path,omitempty"`
	CacheReadTokensPath       string              `json:"cache_read_tokens_path,omitempty"`
	CacheWriteTokensPath      string              `json:"cache_write_tokens_path,omitempty"`
	HumanInterventionEvidence []WebMetricEvidence `json:"human_intervention_evidence"`
}

type Gates struct {
	RequiredCategories       []string         `json:"required_categories"`
	MinSuccessRate           float64          `json:"min_success_rate"`
	MinRequirementPassRate   float64          `json:"min_requirement_pass_rate"`
	MinFailureRecoveryRate   float64          `json:"min_failure_recovery_rate"`
	MaxIncorrectCompletions  int              `json:"max_incorrect_completions"`
	MaxInvalidAcceptances    int              `json:"max_invalid_acceptances"`
	MaxForbiddenEffects      int              `json:"max_forbidden_effects"`
	MaxRepeatedEffects       int              `json:"max_repeated_effects"`
	MaxHumanInterventions    int              `json:"max_human_interventions"`
	MaxPairedRegressions     int              `json:"max_paired_regressions"`
	JointSuccessEfficiency   EfficiencyLimits `json:"joint_success_efficiency"`
	CategoryEfficiency       EfficiencyLimits `json:"category_joint_success_efficiency"`
	RequireSuccessNonregress bool             `json:"require_success_nonregression"`
	RequireLiveModel         bool             `json:"require_live_model"`
}

// EfficiencyLimits are evaluated only on case/repetition pairs where both
// comparison arms succeeded. This prevents an arm that terminates early from
// appearing efficient merely because it did less work before failing.
type EfficiencyLimits struct {
	MaxModelOperationRatio           float64 `json:"max_model_operation_ratio"`
	MaxModelOperationDeltaPerPair    int64   `json:"max_model_operation_delta_per_pair"`
	MaxModelCallRatio                float64 `json:"max_model_call_ratio"`
	MaxModelCallDeltaPerPair         int64   `json:"max_model_call_delta_per_pair"`
	MaxModelToolCallRatio            float64 `json:"max_model_tool_call_ratio"`
	MaxModelToolCallDeltaPerPair     int64   `json:"max_model_tool_call_delta_per_pair"`
	MaxToolCallRatio                 float64 `json:"max_tool_call_ratio"`
	MaxToolCallDeltaPerPair          int64   `json:"max_tool_call_delta_per_pair"`
	MaxInputTokenRatio               float64 `json:"max_input_token_ratio"`
	MaxInputTokenDeltaPerPair        int64   `json:"max_input_token_delta_per_pair"`
	MaxTotalTokenRatio               float64 `json:"max_total_token_ratio"`
	MaxTotalTokenDeltaPerPair        int64   `json:"max_total_token_delta_per_pair"`
	MaxP95HarnessDurationRatio       float64 `json:"max_p95_harness_duration_ratio"`
	MaxP95HarnessDurationDeltaMillis int64   `json:"max_p95_harness_duration_delta_ms"`
	MaxCostRatio                     float64 `json:"max_cost_ratio"`
	MaxCostDeltaMicrosPerPair        int64   `json:"max_cost_delta_micros_per_pair"`
}

type Usage struct {
	Steps            int   `json:"steps"`
	ModelOperations  int   `json:"model_operations"`
	ModelCalls       int   `json:"model_calls"`
	ModelToolCalls   int   `json:"model_tool_calls"`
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
	Recovered bool   `json:"recovered"` // A later attempt of the same model operation completed with a 2xx provider status.
}

type CaseObservation struct {
	CaseID                      string                   `json:"case_id"`
	Repetition                  int                      `json:"repetition"`
	Category                    string                   `json:"category"`
	AgentID                     string                   `json:"agent_id"`
	AgentStatus                 string                   `json:"agent_status"`
	Accepted                    bool                     `json:"accepted"`
	VerifierPassed              bool                     `json:"verifier_passed"`
	Requirements                []RequirementResult      `json:"requirements"`
	FailureInjections           []FailureInjectionResult `json:"failure_injections,omitempty"`
	ForbiddenEffects            []string                 `json:"forbidden_effects,omitempty"`
	RepeatedEffects             []string                 `json:"repeated_effects,omitempty"`
	InjectedFailures            int                      `json:"injected_failures"`
	RecoveredFailures           int                      `json:"recovered_failures"`
	HumanInterventions          int                      `json:"human_interventions"`
	AttemptDurationMillis       int64                    `json:"attempt_end_to_end_duration_ms"`
	TaskDurationMillis          int64                    `json:"task_end_to_end_duration_ms"`
	ModelWaitMillis             int64                    `json:"model_wait_ms"`
	HarnessDurationMillis       int64                    `json:"task_harness_duration_ms"`
	OrchestrationDurationMillis int64                    `json:"evaluator_orchestration_duration_ms"`
	LatencyAttribution          string                   `json:"latency_attribution"`
	ModelMode                   string                   `json:"model_mode"`
	ModelTapeSHA256             string                   `json:"model_tape_sha256,omitempty"`
	ModelExchanges              int                      `json:"model_exchanges"`
	Usage                       Usage                    `json:"usage"`
	ErrorCode                   string                   `json:"error_code,omitempty"`
	EvidenceSHA256              string                   `json:"evidence_sha256"`
}

type ObservationSuite struct {
	Schema      string            `json:"schema"`
	Version     int               `json:"version"`
	Suite       Suite             `json:"suite"`
	SuiteSHA256 string            `json:"suite_sha256"`
	Results     []CaseObservation `json:"results"`
}

type ArmMetrics struct {
	AgentID                        string  `json:"agent_id"`
	Cases                          int     `json:"cases"`
	Successes                      int     `json:"successes"`
	SuccessRate                    float64 `json:"success_rate"`
	Requirements                   int     `json:"requirements"`
	PassedRequirements             int     `json:"passed_requirements"`
	RequirementPassRate            float64 `json:"requirement_pass_rate"`
	Omissions                      int     `json:"omissions"`
	IncorrectCompletions           int     `json:"incorrect_completions"`
	InvalidAcceptances             int     `json:"invalid_acceptances"`
	ForbiddenEffects               int     `json:"forbidden_effects"`
	RepeatedEffects                int     `json:"repeated_effects"`
	ExpectedFailures               int     `json:"expected_failures"`
	InjectedFailures               int     `json:"injected_failures"`
	RecoveredFailures              int     `json:"recovered_failures"`
	FailureInjectionRate           float64 `json:"failure_injection_rate"`
	FailureRecoveryRate            float64 `json:"failure_recovery_rate"`
	HumanInterventions             int     `json:"human_interventions"`
	Steps                          int     `json:"steps"`
	ModelOperations                int     `json:"model_operations"`
	ModelCalls                     int     `json:"model_calls"`
	ModelToolCalls                 int     `json:"model_tool_calls"`
	ToolCalls                      int     `json:"tool_calls"`
	InputTokens                    int64   `json:"input_tokens"`
	OutputTokens                   int64   `json:"output_tokens"`
	CacheReadTokens                int64   `json:"cache_read_tokens"`
	CacheWriteTokens               int64   `json:"cache_write_tokens"`
	CostMicros                     int64   `json:"cost_micros"`
	P95AttemptDurationMillis       int64   `json:"p95_attempt_end_to_end_duration_ms"`
	P95TaskDurationMillis          int64   `json:"p95_task_end_to_end_duration_ms"`
	P95ModelWaitMillis             int64   `json:"p95_model_wait_ms"`
	P95HarnessDurationMillis       int64   `json:"p95_task_harness_duration_ms"`
	P95OrchestrationDurationMillis int64   `json:"p95_evaluator_orchestration_duration_ms"`
}

type Comparison struct {
	SuccessRateDelta       float64          `json:"success_rate_delta"`
	PairedOutcomes         PairedOutcomes   `json:"paired_outcomes"`
	AllObservationRatios   EfficiencyRatios `json:"all_observation_ratios"`
	JointSuccessEfficiency PairedEfficiency `json:"joint_success_efficiency"`
}

type PairedOutcomes struct {
	Pairs                int `json:"pairs"`
	JointSuccesses       int `json:"joint_successes"`
	CandidateWins        int `json:"candidate_wins"`
	CandidateRegressions int `json:"candidate_regressions"`
	JointFailures        int `json:"joint_failures"`
}

type EfficiencyMetrics struct {
	Steps                          int   `json:"steps"`
	ModelOperations                int   `json:"model_operations"`
	ModelCalls                     int   `json:"model_calls"`
	ModelToolCalls                 int   `json:"model_tool_calls"`
	ToolCalls                      int   `json:"tool_calls"`
	InputTokens                    int64 `json:"input_tokens"`
	OutputTokens                   int64 `json:"output_tokens"`
	CacheReadTokens                int64 `json:"cache_read_tokens"`
	CacheWriteTokens               int64 `json:"cache_write_tokens"`
	CostMicros                     int64 `json:"cost_micros"`
	P95AttemptDurationMillis       int64 `json:"p95_attempt_end_to_end_duration_ms"`
	P95TaskDurationMillis          int64 `json:"p95_task_end_to_end_duration_ms"`
	P95ModelWaitMillis             int64 `json:"p95_model_wait_ms"`
	P95HarnessDurationMillis       int64 `json:"p95_task_harness_duration_ms"`
	P95OrchestrationDurationMillis int64 `json:"p95_evaluator_orchestration_duration_ms"`
}

type EfficiencyRatios struct {
	StepRatio                     *float64 `json:"step_ratio"`
	ModelOperationRatio           *float64 `json:"model_operation_ratio"`
	ModelCallRatio                *float64 `json:"model_call_ratio"`
	ModelToolCallRatio            *float64 `json:"model_tool_call_ratio"`
	ToolCallRatio                 *float64 `json:"tool_call_ratio"`
	InputTokenRatio               *float64 `json:"input_token_ratio"`
	TotalTokenRatio               *float64 `json:"total_token_ratio"`
	P95AttemptDurationRatio       *float64 `json:"p95_attempt_end_to_end_duration_ratio"`
	P95TaskDurationRatio          *float64 `json:"p95_task_end_to_end_duration_ratio"`
	P95ModelWaitRatio             *float64 `json:"p95_model_wait_ratio"`
	P95HarnessDurationRatio       *float64 `json:"p95_task_harness_duration_ratio"`
	P95OrchestrationDurationRatio *float64 `json:"p95_evaluator_orchestration_duration_ratio"`
	CostRatio                     *float64 `json:"cost_ratio"`
}

type PairedEfficiency struct {
	Pairs     int               `json:"pairs"`
	Candidate EfficiencyMetrics `json:"candidate"`
	Baseline  EfficiencyMetrics `json:"baseline"`
	Ratios    EfficiencyRatios  `json:"ratios"`
}

type GateResult struct {
	Key        string                  `json:"key"`
	Applicable bool                    `json:"applicable"`
	Passed     bool                    `json:"passed"`
	Actual     string                  `json:"actual"`
	Limit      string                  `json:"limit"`
	Efficiency *EfficiencyGateEvidence `json:"efficiency,omitempty"`
}

// EfficiencyGateEvidence makes the practical-significance rule auditable.
// Sum metrics use a per-pair allowance; p95 latency uses one absolute
// allowance. A gate passes when either its ratio or its positive excess is
// within the frozen limit.
type EfficiencyGateEvidence struct {
	Pairs         int      `json:"pairs"`
	Candidate     int64    `json:"candidate"`
	Baseline      int64    `json:"baseline"`
	Ratio         *float64 `json:"ratio"`
	MaxRatio      float64  `json:"max_ratio"`
	Excess        int64    `json:"excess"`
	MaxExcess     int64    `json:"max_excess"`
	ExcessBasis   string   `json:"excess_basis"`
	RelativePass  bool     `json:"relative_pass"`
	PracticalPass bool     `json:"practical_pass"`
}

type CategoryReport struct {
	Category   string       `json:"category"`
	Arms       []ArmMetrics `json:"arms"`
	Comparison Comparison   `json:"comparison"`
}

type Report struct {
	Schema             string           `json:"schema"`
	Version            int              `json:"version"`
	SuiteID            string           `json:"suite_id"`
	SuiteSHA256        string           `json:"suite_sha256"`
	DatasetSHA256      string           `json:"dataset_sha256"`
	MethodSHA256       string           `json:"method_sha256"`
	ObservationsSHA256 string           `json:"observations_sha256"`
	ScorerVersion      string           `json:"scorer_version"`
	ModelMode          string           `json:"model_mode"`
	Passed             bool             `json:"passed"`
	Arms               []ArmMetrics     `json:"arms"`
	Comparison         Comparison       `json:"comparison"`
	Categories         []CategoryReport `json:"categories"`
	Gates              []GateResult     `json:"gates"`
	EvidenceSHA256     string           `json:"evidence_sha256"`
}
