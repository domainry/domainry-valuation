package evaluation

import (
	"fmt"
	"net/url"
	"strings"
)

// GateRelease is the strict release entry point. Evaluate remains useful for
// development and replay diagnostics; this function rejects evidence that did
// not come from a recorded, live, frozen holdout with real pricing metadata.
func GateRelease(observations ObservationSuite) (Report, error) {
	suite := observations.Suite
	if suite.Split != SplitHoldout || !suite.Frozen || !suite.Gates.RequireLiveModel {
		return Report{}, fmt.Errorf("release gate requires a frozen holdout with live-model enforcement")
	}
	if suite.Pricing.InputMicrosPerMillion <= 0 || suite.Pricing.OutputMicrosPerMillion <= 0 {
		return Report{}, fmt.Errorf("release gate requires positive frozen model pricing")
	}
	endpoint, _ := url.Parse(suite.Model.BaseURL)
	modelIdentity := strings.ToLower(suite.Model.Model + "\x00" + suite.Model.Fingerprint)
	if strings.Contains(modelIdentity, "replace-before-seal") || endpoint == nil || strings.HasSuffix(strings.ToLower(endpoint.Hostname()), ".invalid") {
		return Report{}, fmt.Errorf("release gate rejects placeholder model routing")
	}
	report, err := Evaluate(observations)
	if err != nil {
		return Report{}, err
	}
	if report.ModelMode != ModelModeRecord {
		return Report{}, fmt.Errorf("release gate requires recorded live-model evidence")
	}
	return report, nil
}
