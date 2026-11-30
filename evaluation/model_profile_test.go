package evaluation

import "testing"

func TestApplyModelProfileRetargetsOnlyModelIdentityAndPricing(t *testing.T) {
	base := Suite{ID: "enterprise-development", Budget: Budget{MaxSteps: 3}, Candidate: "candidate", Baseline: "baseline"}
	profile := ModelProfile{
		Schema: ModelProfileSchema, Version: ModelProfileContractVersion, ID: "deepseek-flash-2026-12-01",
		Model:   ModelSpec{Provider: "compatible", Protocol: "chat_completions", Model: "deepseek-flash"},
		Pricing: Pricing{Currency: "USD", RateBasis: pricingRateMaximum, Evidence: FileEvidence{Path: "pricing/deepseek.json"}},
	}
	profiled, err := ApplyModelProfile(base, profile)
	if err != nil {
		t.Fatal(err)
	}
	if profiled.ID != "enterprise-development-deepseek-flash-2026-12-01" || profiled.Model.Model != "deepseek-flash" || profiled.Pricing.RateBasis != pricingRateMaximum || profiled.Budget != base.Budget || profiled.Candidate != base.Candidate || profiled.Baseline != base.Baseline {
		t.Fatalf("profiled suite drifted outside the model boundary: %+v", profiled)
	}
}

func TestApplyModelProfileRejectsSealedOrInvalidInputs(t *testing.T) {
	valid := ModelProfile{Schema: ModelProfileSchema, Version: ModelProfileContractVersion, ID: "model", Pricing: Pricing{Currency: "USD"}}
	if _, err := ApplyModelProfile(Suite{ID: "suite", MethodSHA256: "sealed"}, valid); err == nil {
		t.Fatal("sealed suite accepted a model profile")
	}
	valid.Schema = "unknown"
	if _, err := ApplyModelProfile(Suite{ID: "suite"}, valid); err == nil {
		t.Fatal("invalid model profile was accepted")
	}
}
