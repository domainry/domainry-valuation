package monitoring

import (
	"math"
	"sync"
	"time"

	"github.com/domainry/domainry-evaluation/evaluation"
)

const (
	ObservationWindow = 5 * time.Minute
	bucketWidth       = 10 * time.Second
	bucketCount       = int(ObservationWindow / bucketWidth)
)

type Snapshot struct {
	PlannedAttempts    int64
	ExecutionSlots     int64
	ActiveAttempts     int64
	CompletedAttempts  int64
	FailedAttempts     int64
	ModelCalls         int64
	ModelCallLimit     int64
	CostMicros         int64
	CostLimitMicros    int64
	TaskDurationMillis int64
	RecentCompleted    int64
	RecentFailures     int64
	StartedAt          time.Time
	Finished           bool
	Aborted            bool
}

type completionBucket struct {
	slot      int64
	completed int64
	failed    int64
}

type State struct {
	mu           sync.Mutex
	now          func() time.Time
	snapshot     Snapshot
	buckets      [bucketCount]completionBucket
	traceDetails map[string]traceAttemptDetail
}

func NewState() *State {
	return &State{now: func() time.Time { return time.Now().UTC() }, traceDetails: map[string]traceAttemptDetail{}}
}

func (state *State) RunStarted(plan evaluation.RunPlan) {
	if state == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.snapshot = Snapshot{
		PlannedAttempts: plan.Attempts, ExecutionSlots: plan.ExecutionSlots,
		ModelCallLimit:  multiplySaturated(plan.Attempts, plan.MaxModelCallsPerRun),
		CostLimitMicros: multiplySaturated(plan.Attempts, plan.MaxCostMicrosPerRun),
		StartedAt:       state.now().UTC(),
	}
	state.buckets = [bucketCount]completionBucket{}
	state.traceDetails = map[string]traceAttemptDetail{}
}

func (state *State) AttemptStarted(evaluation.AttemptRef) {
	if state == nil {
		return
	}
	state.mu.Lock()
	state.snapshot.ActiveAttempts++
	state.mu.Unlock()
}

func (state *State) AttemptFinished(ref evaluation.AttemptRef, observation evaluation.CaseObservation, runErr error) {
	if state == nil {
		return
	}
	now := state.now().UTC()
	failed := runErr != nil || observation.AgentStatus != evaluation.RunCompleted || !observation.Accepted || !observation.VerifierPassed
	committedDetail, committed := newTraceAttemptDetail(ref, observation, now, runErr)
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.snapshot.ActiveAttempts > 0 {
		state.snapshot.ActiveAttempts--
	}
	state.snapshot.CompletedAttempts++
	if failed {
		state.snapshot.FailedAttempts++
	}
	state.snapshot.ModelCalls = addSaturated(state.snapshot.ModelCalls, int64(observation.Usage.ModelCalls))
	state.snapshot.CostMicros = addSaturated(state.snapshot.CostMicros, observation.Usage.CostMicros)
	state.snapshot.TaskDurationMillis = addSaturated(state.snapshot.TaskDurationMillis, observation.TaskDurationMillis)
	slot := now.UnixNano() / int64(bucketWidth)
	index := int(slot % int64(bucketCount))
	bucket := &state.buckets[index]
	if bucket.slot != slot {
		*bucket = completionBucket{slot: slot}
	}
	bucket.completed++
	if failed {
		bucket.failed++
	}
	if committed {
		if state.traceDetails == nil {
			state.traceDetails = map[string]traceAttemptDetail{}
		}
		state.traceDetails[committedDetail.ExecutionID] = committedDetail
	}
}

func (state *State) RunFinished(err error) {
	if state == nil {
		return
	}
	state.mu.Lock()
	state.snapshot.Finished = true
	state.snapshot.Aborted = err != nil && state.snapshot.CompletedAttempts < state.snapshot.PlannedAttempts
	state.mu.Unlock()
}

func (state *State) Snapshot(now time.Time) Snapshot {
	if state == nil {
		return Snapshot{}
	}
	now = now.UTC()
	minimumSlot := now.Add(-ObservationWindow).UnixNano() / int64(bucketWidth)
	state.mu.Lock()
	defer state.mu.Unlock()
	out := state.snapshot
	for _, bucket := range state.buckets {
		if bucket.slot <= minimumSlot {
			continue
		}
		out.RecentCompleted += bucket.completed
		out.RecentFailures += bucket.failed
	}
	return out
}

func multiplySaturated(left, right int64) int64 {
	if left <= 0 || right <= 0 {
		return 0
	}
	if left > math.MaxInt64/right {
		return math.MaxInt64
	}
	return left * right
}

func addSaturated(current, value int64) int64 {
	if value <= 0 {
		return current
	}
	if current > math.MaxInt64-value {
		return math.MaxInt64
	}
	return current + value
}

var _ evaluation.RunObserver = (*State)(nil)
