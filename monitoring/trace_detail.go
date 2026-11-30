package monitoring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/domainry/domainry-evaluation/evaluation"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
)

type traceAttemptDetail struct {
	ExecutionID           string
	Ordinal               int64
	Total                 int64
	Status                string
	Accepted              bool
	VerifierPassed        bool
	Requirements          int
	PassedRequirements    int
	InjectedFailures      int
	RecoveredFailures     int
	ForbiddenEffects      int
	RepeatedEffects       int
	HumanInterventions    int
	ErrorCode             string
	Steps                 int
	ModelOperations       int
	ModelCalls            int
	ModelToolCalls        int
	ToolCalls             int
	InputTokens           int64
	OutputTokens          int64
	CacheReadTokens       int64
	CacheWriteTokens      int64
	CostMicros            int64
	AttemptDurationMillis int64
	TaskDurationMillis    int64
	ModelWaitMillis       int64
	HarnessDurationMillis int64
	CompletedAt           time.Time
}

func newTraceAttemptDetail(ref evaluation.AttemptRef, observation evaluation.CaseObservation, completedAt time.Time, runErr error) (traceAttemptDetail, bool) {
	if runErr != nil || ref.Ordinal < 1 || ref.Total < ref.Ordinal || strings.TrimSpace(observation.EvidenceSHA256) == "" {
		return traceAttemptDetail{}, false
	}
	sealed, err := evaluation.SealObservation(observation)
	if err != nil || sealed.EvidenceSHA256 != observation.EvidenceSHA256 {
		return traceAttemptDetail{}, false
	}
	executionID := evaluation.EvaluationAttemptExecutionID(observation.EvidenceSHA256)
	if _, valid := evaluation.EvaluationAttemptObservationSHA256(executionID); !valid {
		return traceAttemptDetail{}, false
	}
	passedRequirements := 0
	for _, requirement := range observation.Requirements {
		if requirement.Passed {
			passedRequirements++
		}
	}
	return traceAttemptDetail{
		ExecutionID: executionID, Ordinal: ref.Ordinal, Total: ref.Total,
		Status: observation.AgentStatus, Accepted: observation.Accepted, VerifierPassed: observation.VerifierPassed,
		Requirements: len(observation.Requirements), PassedRequirements: passedRequirements,
		InjectedFailures: observation.InjectedFailures, RecoveredFailures: observation.RecoveredFailures,
		ForbiddenEffects: len(observation.ForbiddenEffects), RepeatedEffects: len(observation.RepeatedEffects), HumanInterventions: observation.HumanInterventions,
		ErrorCode: evaluationTraceDetailErrorCode(observation.ErrorCode),
		Steps:     observation.Usage.Steps, ModelOperations: observation.Usage.ModelOperations, ModelCalls: observation.Usage.ModelCalls,
		ModelToolCalls: observation.Usage.ModelToolCalls, ToolCalls: observation.Usage.ToolCalls,
		InputTokens: observation.Usage.InputTokens, OutputTokens: observation.Usage.OutputTokens,
		CacheReadTokens: observation.Usage.CacheReadTokens, CacheWriteTokens: observation.Usage.CacheWriteTokens, CostMicros: observation.Usage.CostMicros,
		AttemptDurationMillis: observation.AttemptDurationMillis, TaskDurationMillis: observation.TaskDurationMillis,
		ModelWaitMillis: observation.ModelWaitMillis, HarnessDurationMillis: observation.HarnessDurationMillis,
		CompletedAt: completedAt.UTC(),
	}, true
}

func (state *State) EvaluationTraceDetail(_ context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if state == nil {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
	}
	if err := request.Validate(); err != nil || request.Owner != ownerEvaluation || request.SpanKind != evaluation.EvaluationAttemptSpanKind || request.OperationKey != evaluation.EvaluationAttemptOperation || request.Attempt == nil || request.Step != nil {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if _, valid := evaluation.EvaluationAttemptObservationSHA256(request.OwnerExecutionID); !valid {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, nil)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	if request.ContentReference != evaluation.EvaluationAttemptContentReference(request.OwnerExecutionID) {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	state.mu.Lock()
	record, found := state.traceDetails[request.OwnerExecutionID]
	state.mu.Unlock()
	if !found || record.Ordinal != int64(*request.Attempt) {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	attempt, err := evaluationTraceDetailSection("attempt", "Attempt", map[string]any{
		"ordinal": record.Ordinal, "total": record.Total,
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	outcome, err := evaluationTraceDetailSection("outcome", "Outcome", map[string]any{
		"status": record.Status, "accepted": record.Accepted, "verifier_passed": record.VerifierPassed,
		"requirements": record.Requirements, "passed_requirements": record.PassedRequirements,
		"injected_failures": record.InjectedFailures, "recovered_failures": record.RecoveredFailures,
		"forbidden_effect_count": record.ForbiddenEffects, "repeated_effect_count": record.RepeatedEffects,
		"human_interventions": record.HumanInterventions, "error_code": record.ErrorCode,
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	usage, err := evaluationTraceDetailSection("usage", "Usage", map[string]any{
		"steps": record.Steps, "model_operations": record.ModelOperations, "model_calls": record.ModelCalls,
		"model_tool_calls": record.ModelToolCalls, "tool_calls": record.ToolCalls,
		"input_tokens": record.InputTokens, "output_tokens": record.OutputTokens,
		"cache_read_tokens": record.CacheReadTokens, "cache_write_tokens": record.CacheWriteTokens,
		"cost_micros": record.CostMicros,
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	timing, err := evaluationTraceDetailSection("timing", "Timing", map[string]any{
		"attempt_duration_ms": record.AttemptDurationMillis, "task_duration_ms": record.TaskDurationMillis,
		"model_wait_ms": record.ModelWaitMillis, "harness_duration_ms": record.HarnessDurationMillis,
		"completed_at": record.CompletedAt,
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, evaluationTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	return monitoringcontract.TraceDetail{
		ContractVersion: monitoringcontract.TraceDetailContractVersion,
		Owner:           request.Owner, OwnerExecutionID: request.OwnerExecutionID, ContentReference: request.ContentReference,
		SpanKind: request.SpanKind, Title: "Evaluation attempt evidence",
		Sections: []monitoringcontract.TraceDetailSection{attempt, outcome, usage, timing},
		Redacted: true, RetrievedAt: time.Now().UTC(),
	}, nil
}

func evaluationTraceDetailSection(key, label string, value any) (monitoringcontract.TraceDetailSection, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return monitoringcontract.TraceDetailSection{}, err
	}
	originalBytes, truncated := int64(len(payload)), false
	if len(payload) > monitoringcontract.TraceDetailMaxSectionBytes {
		digest := sha256.Sum256(payload)
		payload, err = json.Marshal(map[string]any{"truncated": true, "original_bytes": originalBytes, "content_sha256": hex.EncodeToString(digest[:])})
		if err != nil {
			return monitoringcontract.TraceDetailSection{}, err
		}
		truncated = true
	}
	digest := sha256.Sum256(payload)
	return monitoringcontract.TraceDetailSection{
		Key: key, Label: label, MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: payload,
		PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: originalBytes, Truncated: truncated,
		RedactionLabels: []string{"workspace_identity", "case_identity", "agent_identity", "suite_identity", "prompt", "response", "credential", "workspace_path", "requirement_identity", "requirement_evidence", "verifier_explanation", "effect_identity", "model_tape"},
	}, nil
}

func evaluationTraceDetailErrorCode(candidate string) string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return ""
	}
	for index, current := range candidate {
		if index == 0 && !isEvaluationTraceDetailAlphaNumeric(current) || index > 0 && !isEvaluationTraceDetailAlphaNumeric(current) && current != '.' && current != '_' && current != '-' {
			return "evaluation.attempt_failed"
		}
	}
	if len(candidate) > 128 {
		return "evaluation.attempt_failed"
	}
	return candidate
}

func isEvaluationTraceDetailAlphaNumeric(value rune) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9'
}

func evaluationTraceDetailError(code monitoringcontract.TraceDetailErrorCode, err error) error {
	return monitoringcontract.NewTraceDetailError(code, err)
}
