package evaluation

import "testing"

func TestMethodSHA256BindsModelTapeContractVersion(t *testing.T) {
	suite := Suite{ScorerVersion: CurrentScorer, Surface: SurfaceWeb}
	current, err := MethodSHA256(suite)
	if err != nil {
		t.Fatal(err)
	}
	different, err := methodSHA256(suite, modelTapeVersion+1)
	if err != nil {
		t.Fatal(err)
	}
	if current == different {
		t.Fatal("evaluation method hash does not bind the model tape contract version")
	}
}
