package monitoring

import (
	"context"
	"fmt"
	"math"
	"time"

	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
)

const (
	ownerEvaluation               = "evaluation"
	capacityExecutionSlots        = "evaluation.execution_slots"
	capacityModelCallBudget       = "evaluation.model_call_budget"
	capacityCostBudget            = "evaluation.cost_budget"
	queueRunPlan                  = "evaluation.run_plan"
	dependencyRunOutcomes         = "evaluation.run_outcomes"
	sloAttemptSuccess             = "evaluation.attempt_success"
	freshnessSeconds        int64 = 30
)

type SnapshotSource interface {
	Snapshot(time.Time) Snapshot
}

type TraceDetailSource interface {
	EvaluationTraceDetail(context.Context, monitoringcontract.TraceDetailRequest, monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error)
}

type Provider struct {
	source     SnapshotSource
	descriptor monitoringcontract.OwnerDescriptor
	now        func() time.Time
}

func NewProvider(source SnapshotSource, topology string) (*Provider, error) {
	if source == nil {
		return nil, fmt.Errorf("Evaluation monitoring snapshot source is required")
	}
	if topology != "module" && topology != "saas" {
		return nil, fmt.Errorf("Evaluation monitoring topology %q is invalid", topology)
	}
	descriptor := monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{
		Owner: ownerEvaluation, Module: ownerEvaluation, Service: "domainry-evaluation", Topology: topology, FreshnessSeconds: freshnessSeconds,
		CapacityKeys: []string{capacityExecutionSlots, capacityModelCallBudget, capacityCostBudget},
		QueueKeys:    []string{queueRunPlan}, DependencyKeys: []string{dependencyRunOutcomes}, SLOKeys: []string{sloAttemptSuccess},
	})
	return &Provider{source: source, descriptor: descriptor, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (provider *Provider) Descriptor() monitoringcontract.OwnerDescriptor { return provider.descriptor }

func (provider *Provider) ResolveTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if err := request.Validate(); err != nil || request.Owner != ownerEvaluation {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	source, ok := provider.source.(TraceDetailSource)
	if !ok || source == nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
	}
	detail, err := source.EvaluationTraceDetail(ctx, request, principal)
	if err != nil {
		return monitoringcontract.TraceDetail{}, err
	}
	if err := detail.ValidateFor(request); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	return detail, nil
}

func (provider *Provider) Observe(context.Context) (monitoringcontract.OwnerObservation, error) {
	observedAt := provider.now().UTC()
	snapshot := provider.source.Snapshot(observedAt)
	observation := monitoringcontract.OwnerObservation{
		Descriptor: provider.descriptor, ObservedAt: observedAt,
		Capacities: []monitoringcontract.CapacityObservation{
			executionCapacity(snapshot, observedAt),
			budgetCapacity(capacityModelCallBudget, "model_calls", snapshot.ModelCalls, snapshot.ModelCallLimit, "evaluation.model_call_budget", observedAt),
			budgetCapacity(capacityCostBudget, "cost_budget", snapshot.CostMicros, snapshot.CostLimitMicros, "evaluation.cost_budget", observedAt),
		},
		Queues:       []monitoringcontract.QueueObservation{runPlanQueue(snapshot, observedAt)},
		Dependencies: []monitoringcontract.DependencyObservation{runOutcomesDependency(snapshot, observedAt)},
		SLOInputs:    []monitoringcontract.SLOInput{attemptSuccessSLO(snapshot, observedAt)},
	}
	observation.Status = evaluationStatus(observation)
	return observation.Normalize(), nil
}

func executionCapacity(snapshot Snapshot, observedAt time.Time) monitoringcontract.CapacityObservation {
	if snapshot.ExecutionSlots <= 0 {
		return monitoringcontract.CapacityObservation{
			Key: capacityExecutionSlots, Owner: ownerEvaluation, ResourceKind: "attempt_workers",
			Meta: monitoringcontract.UnknownMeta("evaluation_runner", "slots", "evaluation.execution_slots_unknown"), State: monitoringcontract.CapacityStateUnknown, ThresholdProfile: "evaluation.execution_slots",
		}
	}
	return monitoringcontract.CapacityObservation{
		Key: capacityExecutionSlots, Owner: ownerEvaluation, ResourceKind: "attempt_workers",
		Meta:    monitoringcontract.AvailableMeta(observedAt, "evaluation_runner", "slots", 0),
		Current: monitoringcontract.Number(float64(snapshot.ActiveAttempts)), ConfiguredLimit: monitoringcontract.Number(float64(snapshot.ExecutionSlots)), State: monitoringcontract.CapacityStateNormal, ThresholdProfile: "evaluation.execution_slots",
	}
}

func budgetCapacity(key, kind string, current, limit int64, profile string, observedAt time.Time) monitoringcontract.CapacityObservation {
	if limit <= 0 {
		return monitoringcontract.CapacityObservation{
			Key: key, Owner: ownerEvaluation, ResourceKind: kind,
			Meta: monitoringcontract.UnknownMeta("evaluation_suite_budget", kind, "evaluation.budget_unknown"), State: monitoringcontract.CapacityStateUnknown, ThresholdProfile: profile,
		}
	}
	state := monitoringcontract.CapacityStateNormal
	ratio := float64(current) / float64(limit)
	switch {
	case current >= limit:
		state = monitoringcontract.CapacityStateExhausted
	case ratio >= .95:
		state = monitoringcontract.CapacityStateCritical
	case ratio >= .8:
		state = monitoringcontract.CapacityStateWarning
	}
	unit := "calls"
	if key == capacityCostBudget {
		unit = "usd_micros"
	}
	return monitoringcontract.CapacityObservation{
		Key: key, Owner: ownerEvaluation, ResourceKind: kind,
		Meta:    monitoringcontract.AvailableMeta(observedAt, "evaluation_suite_budget", unit, 0),
		Current: monitoringcontract.Number(float64(current)), ConfiguredLimit: monitoringcontract.Number(float64(limit)), State: state, ThresholdProfile: profile,
	}
}

func runPlanQueue(snapshot Snapshot, observedAt time.Time) monitoringcontract.QueueObservation {
	depth := max(snapshot.PlannedAttempts-snapshot.CompletedAttempts, 0)
	completionRate := float64(snapshot.RecentCompleted) / ObservationWindow.Seconds()
	state := monitoringcontract.QueueStateStable
	switch {
	case depth > 0 && snapshot.Aborted:
		state = monitoringcontract.QueueStateNotConverging
	case depth > 0 && (snapshot.ActiveAttempts > 0 || snapshot.RecentCompleted > 0):
		state = monitoringcontract.QueueStateConverging
	}
	out := monitoringcontract.QueueObservation{
		Key: queueRunPlan, Owner: ownerEvaluation,
		Meta:  monitoringcontract.AvailableMeta(observedAt, "evaluation_run_plan", "attempts", int64(ObservationWindow.Seconds())),
		Depth: monitoringcontract.Number(float64(depth)), CompletionRate: monitoringcontract.Number(completionRate), State: state,
	}
	if depth > 0 && !snapshot.StartedAt.IsZero() {
		out.OldestAgeSeconds = monitoringcontract.Number(math.Max(observedAt.Sub(snapshot.StartedAt).Seconds(), 0))
	}
	if depth > 0 && completionRate > 0 {
		out.DrainETASeconds = monitoringcontract.Number(float64(depth) / completionRate)
	}
	return out
}

func runOutcomesDependency(snapshot Snapshot, observedAt time.Time) monitoringcontract.DependencyObservation {
	state := monitoringcontract.DependencyAvailable
	remaining := snapshot.PlannedAttempts - snapshot.CompletedAttempts
	if snapshot.Aborted && remaining > 0 {
		state = monitoringcontract.DependencyUnavailable
	} else if snapshot.FailedAttempts > 0 {
		state = monitoringcontract.DependencyDegraded
	}
	out := monitoringcontract.DependencyObservation{
		Key: dependencyRunOutcomes, Owner: ownerEvaluation, Kind: "evaluation_runner", Required: true,
		Meta: monitoringcontract.AvailableMeta(observedAt, "evaluation_attempt_outcomes", "state", 0), State: state,
	}
	if snapshot.CompletedAttempts > 0 {
		out.ErrorRatio = monitoringcontract.Number(float64(snapshot.FailedAttempts) / float64(snapshot.CompletedAttempts))
		out.LatencySeconds = monitoringcontract.Number(float64(snapshot.TaskDurationMillis) / float64(snapshot.CompletedAttempts) / 1000)
	}
	return out
}

func attemptSuccessSLO(snapshot Snapshot, observedAt time.Time) monitoringcontract.SLOInput {
	return monitoringcontract.SLOInput{
		Key: sloAttemptSuccess, Owner: ownerEvaluation,
		Meta:      monitoringcontract.AvailableMeta(observedAt, "evaluation_attempt_outcomes", "attempts", 0),
		Objective: monitoringcontract.Number(.99), Total: monitoringcontract.Number(float64(snapshot.CompletedAttempts)),
		Good: monitoringcontract.Number(float64(snapshot.CompletedAttempts - snapshot.FailedAttempts)), Bad: monitoringcontract.Number(float64(snapshot.FailedAttempts)),
	}
}

func evaluationStatus(observation monitoringcontract.OwnerObservation) monitoringcontract.OwnerStatus {
	for _, dependency := range observation.Dependencies {
		if dependency.Required && dependency.State == monitoringcontract.DependencyUnavailable {
			return monitoringcontract.OwnerStatusUnavailable
		}
	}
	status := monitoringcontract.OwnerStatusHealthy
	for _, capacity := range observation.Capacities {
		if capacity.Key != capacityExecutionSlots && capacity.State != monitoringcontract.CapacityStateNormal {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	for _, queue := range observation.Queues {
		if queue.State == monitoringcontract.QueueStateNotConverging {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	for _, dependency := range observation.Dependencies {
		if dependency.Required && dependency.State != monitoringcontract.DependencyAvailable {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	return status
}

var _ monitoringmodulehost.Provider = (*Provider)(nil)
var _ monitoringmodulehost.TraceDetailResolver = (*Provider)(nil)
