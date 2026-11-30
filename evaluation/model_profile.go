package evaluation

import "fmt"

const (
	ModelProfileSchema          = "domainry_evaluation_model_profile"
	ModelProfileContractVersion = 1
)

// ModelProfile retargets an unsealed suite without copying its tasks, agents,
// budgets or gates. Seal resolves the profile's pricing evidence relative to
// the base suite, then emits a complete standalone suite whose method hash
// binds the selected model and price basis.
type ModelProfile struct {
	Schema  string    `json:"schema"`
	Version int       `json:"version"`
	ID      string    `json:"id"`
	Model   ModelSpec `json:"model"`
	Pricing Pricing   `json:"pricing"`
}

func ApplyModelProfile(suite Suite, profile ModelProfile) (Suite, error) {
	if profile.Schema != ModelProfileSchema || profile.Version != ModelProfileContractVersion || !identifier.MatchString(profile.ID) || pricingUnconfigured(profile.Pricing) {
		return Suite{}, fmt.Errorf("evaluation model profile is invalid")
	}
	if suite.DatasetSHA256 != "" || suite.MethodSHA256 != "" {
		return Suite{}, fmt.Errorf("evaluation model profile requires an unsealed suite")
	}
	suite.ID += "-" + profile.ID
	if !identifier.MatchString(suite.ID) {
		return Suite{}, fmt.Errorf("profiled evaluation suite identity is invalid")
	}
	suite.Model = profile.Model
	suite.Pricing = profile.Pricing
	return suite, nil
}
