package monitoring

import (
	"errors"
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

func capacityByKey(observation monitoringcontract.OwnerObservation, key string) *monitoringcontract.CapacityObservation {
	for index := range observation.Capacities {
		if observation.Capacities[index].Key == key {
			return &observation.Capacities[index]
		}
	}
	return nil
}
