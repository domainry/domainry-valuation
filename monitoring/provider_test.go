package monitoring

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-evaluation/evaluation"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
)

func TestProviderExposesBoundedEvaluationPlanBudgetAndOutcomes(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	state := NewState()
	state.now = func() time.Time { return now }
	state.RunStarted(evaluation.RunPlan{Attempts: 4, ExecutionSlots: 1, MaxModelCallsPerRun: 10, MaxCostMicrosPerRun: 100})
	state.AttemptStarted(evaluation.AttemptRef{Ordinal: 1, Total: 4})
	state.AttemptFinished(evaluation.AttemptRef{Ordinal: 1, Total: 4}, evaluation.CaseObservation{
		AgentStatus: evaluation.RunCompleted, Accepted: true, VerifierPassed: true, TaskDurationMillis: 2_000,
		Usage: evaluation.Usage{ModelCalls: 5, CostMicros: 50},
	}, nil)
	state.AttemptStarted(evaluation.AttemptRef{Ordinal: 2, Total: 4})
	state.AttemptFinished(evaluation.AttemptRef{Ordinal: 2, Total: 4}, evaluation.CaseObservation{
		AgentStatus: evaluation.RunFailed, TaskDurationMillis: 3_000, Usage: evaluation.Usage{ModelCalls: 6, CostMicros: 100},
	}, nil)

	provider, err := NewProvider(state, "module")
	if err != nil {
		t.Fatal(err)
	}
	provider.now = func() time.Time { return now }
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if observation.Status != monitoringcontract.OwnerStatusDegraded || observation.Descriptor.Owner != "evaluation" {
		t.Fatalf("unexpected Evaluation observation: %#v", observation)
	}
	if got := capacityByKey(observation, capacityExecutionSlots); got == nil || got.Current == nil || *got.Current != 0 || got.ConfiguredLimit == nil || *got.ConfiguredLimit != 1 || got.State != monitoringcontract.CapacityStateNormal {
		t.Fatalf("execution slot capacity is incomplete: %#v", got)
	}
	if got := capacityByKey(observation, capacityModelCallBudget); got == nil || got.Current == nil || *got.Current != 11 || got.ConfiguredLimit == nil || *got.ConfiguredLimit != 40 {
		t.Fatalf("model-call budget is incomplete: %#v", got)
	}
	if got := capacityByKey(observation, capacityCostBudget); got == nil || got.Current == nil || *got.Current != 150 || got.ConfiguredLimit == nil || *got.ConfiguredLimit != 400 {
		t.Fatalf("cost budget is incomplete: %#v", got)
	}
	queue := observation.Queues[0]
	if queue.Depth == nil || *queue.Depth != 2 || queue.CompletionRate == nil || *queue.CompletionRate != float64(2)/ObservationWindow.Seconds() || queue.State != monitoringcontract.QueueStateConverging || queue.DrainETASeconds == nil {
		t.Fatalf("run plan is not actionable: %#v", queue)
	}
	dependency := observation.Dependencies[0]
	if dependency.State != monitoringcontract.DependencyDegraded || dependency.ErrorRatio == nil || *dependency.ErrorRatio != .5 || dependency.LatencySeconds == nil || *dependency.LatencySeconds != 2.5 {
		t.Fatalf("run outcomes are incomplete: %#v", dependency)
	}
	slo := observation.SLOInputs[0]
	if slo.Total == nil || *slo.Total != 2 || slo.Good == nil || *slo.Good != 1 || slo.Bad == nil || *slo.Bad != 1 {
		t.Fatalf("attempt success SLO is incomplete: %#v", slo)
	}
}

func TestProviderMarksAbortedInMemoryPlanUnavailable(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	state := NewState()
	state.now = func() time.Time { return now }
	state.RunStarted(evaluation.RunPlan{Attempts: 2, ExecutionSlots: 1, MaxModelCallsPerRun: 1, MaxCostMicrosPerRun: 1})
	state.RunFinished(errors.New("runner aborted"))
	provider, err := NewProvider(state, "module")
	if err != nil {
		t.Fatal(err)
	}
	provider.now = func() time.Time { return now.Add(time.Minute) }
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if observation.Status != monitoringcontract.OwnerStatusUnavailable || observation.Queues[0].State != monitoringcontract.QueueStateNotConverging || observation.Dependencies[0].State != monitoringcontract.DependencyUnavailable {
		t.Fatalf("aborted run was not explicit: %#v", observation)
	}
}

func TestProviderRejectsMissingSourceAndInvalidTopology(t *testing.T) {
	if _, err := NewProvider(nil, "module"); err == nil {
		t.Fatal("nil source accepted")
	}
	if _, err := NewProvider(NewState(), "cli"); err == nil {
		t.Fatal("invalid topology accepted")
	}
}

func TestProviderResolvesOnlyCommittedRedactedEvaluationAttemptEvidence(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	state := NewState()
	state.now = func() time.Time { return now }
	state.RunStarted(evaluation.RunPlan{Attempts: 2, ExecutionSlots: 1})
	ref := evaluation.AttemptRef{Ordinal: 1, Total: 2}
	state.AttemptStarted(ref)
	observation, err := evaluation.SealObservation(evaluation.CaseObservation{
		CaseID: "case-private-123", AgentID: "agent-private-123", Category: "category-private-123", Repetition: 1,
		AgentStatus: evaluation.RunCompleted, Accepted: true, VerifierPassed: true,
		Requirements:     []evaluation.RequirementResult{{ID: "requirement-private-123", Passed: true, Evidence: []string{"evidence-private-123"}, Explanation: "explanation-private-123"}},
		ForbiddenEffects: []string{"forbidden-private-123"}, RepeatedEffects: []string{"repeated-private-123"},
		InjectedFailures: 2, RecoveredFailures: 1, HumanInterventions: 3,
		AttemptDurationMillis: 900, TaskDurationMillis: 700, ModelWaitMillis: 400, HarnessDurationMillis: 300,
		ModelMode: evaluation.ModelModeRecord, ErrorCode: "evaluation.agent_failed",
		Usage: evaluation.Usage{Steps: 4, ModelOperations: 3, ModelCalls: 2, ModelToolCalls: 1, ToolCalls: 5, InputTokens: 100, OutputTokens: 20, CacheReadTokens: 10, CacheWriteTokens: 5, CostMicros: 250},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.AttemptFinished(ref, observation, nil)
	provider, err := NewProvider(state, "module")
	if err != nil {
		t.Fatal(err)
	}
	executionID := evaluation.EvaluationAttemptExecutionID(observation.EvidenceSHA256)
	attempt := 1
	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: ownerEvaluation,
		OwnerExecutionID: executionID, ContentReference: evaluation.EvaluationAttemptContentReference(executionID),
		SpanKind: evaluation.EvaluationAttemptSpanKind, OperationKey: evaluation.EvaluationAttemptOperation, Attempt: &attempt,
	}
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace-private-123", SubjectID: "operator-private-123", RequestID: strings.Repeat("1", 32)}
	detail, err := provider.ResolveTraceDetail(t.Context(), request, principal)
	if err != nil || detail.ValidateFor(request) != nil {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	encoded, _ := json.Marshal(detail)
	text := string(encoded)
	for _, required := range []string{`"ordinal":1`, `"total":2`, `"status":"completed"`, `"passed_requirements":1`, `"model_calls":2`, `"cost_micros":250`, `"attempt_duration_ms":900`} {
		if !strings.Contains(text, required) {
			t.Fatalf("authorized evidence %q missing: %s", required, text)
		}
	}
	for _, forbidden := range []string{observation.CaseID, observation.AgentID, observation.Category, "requirement-private-123", "evidence-private-123", "explanation-private-123", "forbidden-private-123", "repeated-private-123", principal.WorkspaceID, principal.SubjectID} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("private value %q escaped into detail: %s", forbidden, text)
		}
	}

	request.ContentReference = evaluation.EvaluationAttemptContentReference(evaluation.EvaluationAttemptExecutionID(strings.Repeat("b", 64)))
	if _, err = provider.ResolveTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("forged reference err=%v", err)
	}
	request.ContentReference = evaluation.EvaluationAttemptContentReference(executionID)
	futureAttempt := 2
	request.Attempt = &futureAttempt
	if _, err = provider.ResolveTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("future attempt err=%v", err)
	}

	unsealed := observation
	unsealed.EvidenceSHA256 = ""
	state.AttemptFinished(evaluation.AttemptRef{Ordinal: 2, Total: 2}, unsealed, nil)
	request.OwnerExecutionID = evaluation.EvaluationAttemptExecutionID(strings.Repeat("c", 64))
	request.ContentReference = evaluation.EvaluationAttemptContentReference(request.OwnerExecutionID)
	request.Attempt = &futureAttempt
	if _, err = provider.ResolveTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("uncommitted observation detail err=%v", err)
	}
}

func capacityByKey(observation monitoringcontract.OwnerObservation, key string) *monitoringcontract.CapacityObservation {
	for index := range observation.Capacities {
		if observation.Capacities[index].Key == key {
			return &observation.Capacities[index]
		}
	}
	return nil
}
