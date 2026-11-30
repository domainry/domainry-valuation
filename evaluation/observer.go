package evaluation

const MaximumRunAttempts = 1024

// RunPlan is the exact bounded work and budget frozen by one suite execution.
// The runner is sequential, so ExecutionSlots is always one.
type RunPlan struct {
	Attempts            int64
	ExecutionSlots      int64
	MaxModelCallsPerRun int64
	MaxCostMicrosPerRun int64
}

type AttemptRef struct {
	Ordinal int64
	Total   int64
}

// RunObserver receives lifecycle facts without owning evaluation behavior.
// Implementations must remain in-process; RunSuite has no durable worker queue.
type RunObserver interface {
	RunStarted(RunPlan)
	AttemptStarted(AttemptRef)
	AttemptFinished(AttemptRef, CaseObservation, error)
	RunFinished(error)
}

func runPlan(suite Suite) RunPlan {
	attempts := int64(len(suite.Cases)) * int64(suite.Repetitions) * int64(len(suite.Agents))
	return RunPlan{
		Attempts: attempts, ExecutionSlots: 1,
		MaxModelCallsPerRun: int64(suite.Budget.MaxModelCalls), MaxCostMicrosPerRun: suite.Budget.MaxCostMicros,
	}
}
