package evaluation

import "testing"

func TestMethodSHA256BindsModelTapeContractVersion(t *testing.T) {
	suite := Suite{ScorerVersion: CurrentWebScorer, ExecutionSchedule: ScheduleCounterbalancedRotation, Surface: SurfaceWeb}
	current, err := MethodSHA256(suite)
	if err != nil {
		t.Fatal(err)
	}
	different, err := methodSHA256(suite, RunnerContractVersion, modelTapeVersion+1)
	if err != nil {
		t.Fatal(err)
	}
	if current == different {
		t.Fatal("evaluation method hash does not bind the model tape contract version")
	}
}

func TestMethodSHA256BindsRunnerContractVersion(t *testing.T) {
	suite := fixtureSuite(t)
	current, err := MethodSHA256(suite)
	if err != nil {
		t.Fatal(err)
	}
	different, err := methodSHA256(suite, RunnerContractVersion+1, modelTapeVersion)
	if err != nil {
		t.Fatal(err)
	}
	if current == different {
		t.Fatal("evaluation method hash does not bind the runner contract version")
	}
}

func TestMethodSHA256BindsExecutionSchedule(t *testing.T) {
	suite := Suite{ScorerVersion: CurrentWebScorer, ExecutionSchedule: ScheduleCounterbalancedRotation, Surface: SurfaceWeb}
	current, err := MethodSHA256(suite)
	if err != nil {
		t.Fatal(err)
	}
	suite.ExecutionSchedule = "counterbalanced_rotation_v2"
	different, err := MethodSHA256(suite)
	if err != nil {
		t.Fatal(err)
	}
	if current == different {
		t.Fatal("evaluation method hash does not bind the execution schedule")
	}
}

func TestCounterbalancedAgentsBalancesEveryOrdinalPosition(t *testing.T) {
	agents := []AgentSpec{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	positions := map[string][]int{"a": make([]int, len(agents)), "b": make([]int, len(agents)), "c": make([]int, len(agents))}
	for block := 0; block < 6; block++ {
		ordered := counterbalancedAgents(agents, block)
		for position, agent := range ordered {
			positions[agent.ID][position]++
		}
	}
	for agent, counts := range positions {
		for position, count := range counts {
			if count != 2 {
				t.Fatalf("Agent %s occupied position %d %d times, want 2", agent, position, count)
			}
		}
	}
	if agents[0].ID != "a" || agents[1].ID != "b" || agents[2].ID != "c" {
		t.Fatalf("counterbalancing mutated the frozen Agent order: %+v", agents)
	}
}
