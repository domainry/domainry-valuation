package main

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/domainry/domainry-evaluation/evaluation"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringremote "github.com/domainry/domainry-monitoring-sdk/remote"
)

func TestEvaluationRunMonitorPublishesRealStateAndResolvesCommittedAttempt(t *testing.T) {
	monitor, err := openEvaluationRunMonitor("127.0.0.1:0", "service-secret", "test-version")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = monitor.Close(t.Context()) })
	state := monitor.State()
	state.RunStarted(evaluation.RunPlan{Attempts: 1, ExecutionSlots: 1, MaxModelCallsPerRun: 8, MaxCostMicrosPerRun: 10_000})
	ref := evaluation.AttemptRef{Ordinal: 1, Total: 1}
	state.AttemptStarted(ref)
	observation, err := evaluation.SealObservation(evaluation.CaseObservation{
		CaseID: "private-case", AgentID: "private-agent", Repetition: 1, Category: "repair",
		AgentStatus: evaluation.RunCompleted, Accepted: true, VerifierPassed: true,
		Requirements:          []evaluation.RequirementResult{{ID: "verified", Passed: true, Evidence: []string{"private-evidence"}}},
		Usage:                 evaluation.Usage{Steps: 2, ModelCalls: 1, InputTokens: 10, OutputTokens: 5, CostMicros: 100},
		AttemptDurationMillis: 40, TaskDurationMillis: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	state.AttemptFinished(ref, observation, nil)
	state.RunFinished(nil)

	client, err := monitoringremote.NewClient(monitoringremote.Config{Endpoint: "http://" + monitor.Address(), Token: "service-secret"})
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := client.Descriptor(t.Context())
	if err != nil || len(descriptor.Capabilities) != 2 {
		t.Fatalf("descriptor=%+v err=%v", descriptor, err)
	}
	snapshot, err := client.Snapshot(t.Context())
	if err != nil || len(snapshot.Owners) != 1 || snapshot.Owners[0].Descriptor.Owner != "evaluation" {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	executionID := evaluation.EvaluationAttemptExecutionID(observation.EvidenceSHA256)
	attempt := 1
	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: "evaluation", OwnerExecutionID: executionID,
		ContentReference: evaluation.EvaluationAttemptContentReference(executionID), SpanKind: evaluation.EvaluationAttemptSpanKind,
		OperationKey: evaluation.EvaluationAttemptOperation, Attempt: &attempt,
	}
	detail, err := client.ResolveTraceDetail(t.Context(), request, monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace", SubjectID: "operator", RequestID: strings.Repeat("1", 32)})
	if err != nil || detail.ValidateFor(request) != nil || !detail.Redacted {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	encoded := string(detail.Sections[0].Content)
	if strings.Contains(encoded, "private-case") || strings.Contains(encoded, "private-agent") || strings.Contains(encoded, "private-evidence") {
		t.Fatalf("private benchmark identity leaked: %s", encoded)
	}

	response, err := http.Get("http://" + monitor.Address() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(payload), `domainry_owner_capacity_limit{owner="evaluation",key="execution_slots",unit="slots"} 1`) {
		t.Fatalf("metrics status=%d body=%s", response.StatusCode, payload)
	}
}
