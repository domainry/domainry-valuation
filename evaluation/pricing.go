package evaluation

import (
	"fmt"
	"time"
)

const (
	pricingEvidenceSchema  = "domainry_evaluation_pricing_evidence"
	pricingEvidenceVersion = 2
	pricingDimensionInput  = "input"
	pricingDimensionRead   = "cache_read"
	pricingDimensionWrite  = "cache_write"
	pricingDimensionOutput = "output"
	pricingRatePublished   = "published"
	pricingRateMaximum     = "published_maximum"
)

type pricingEvidenceDocument struct {
	Schema           string                  `json:"schema"`
	Version          int                     `json:"version"`
	Model            string                  `json:"model"`
	ModelFingerprint string                  `json:"model_fingerprint"`
	Currency         string                  `json:"currency"`
	Unit             string                  `json:"unit"`
	EffectiveDate    string                  `json:"effective_date"`
	RetrievedDate    string                  `json:"retrieved_date"`
	RateBasis        string                  `json:"rate_basis"`
	Sources          []pricingEvidenceSource `json:"sources"`
	Derivation       pricingDerivation       `json:"derivation"`
}

type pricingEvidenceSource struct {
	URL   string            `json:"url"`
	Claim map[string]string `json:"claim"`
}

type pricingDerivation struct {
	Formula                    string   `json:"formula"`
	Input                      string   `json:"input"`
	CacheRead                  string   `json:"cache_read"`
	CacheWrite                 string   `json:"cache_write"`
	Output                     string   `json:"output"`
	ZeroPriceDimensions        []string `json:"zero_price_dimensions"`
	InputMicrosPerMillion      int64    `json:"input_micros_per_million"`
	CacheReadMicrosPerMillion  int64    `json:"cache_read_micros_per_million"`
	CacheWriteMicrosPerMillion int64    `json:"cache_write_micros_per_million"`
	OutputMicrosPerMillion     int64    `json:"output_micros_per_million"`
}

func validatePricingEvidenceFile(path string, suite Suite) error {
	var evidence pricingEvidenceDocument
	if err := decodeStrictJSONFile(path, &evidence); err != nil {
		return fmt.Errorf("decode pricing evidence: %w", err)
	}
	pricing := suite.Pricing
	if evidence.Schema != pricingEvidenceSchema || evidence.Version != pricingEvidenceVersion ||
		evidence.Model != suite.Model.Model || evidence.ModelFingerprint != suite.Model.Fingerprint ||
		evidence.Currency != pricing.Currency || evidence.Unit != "per_1m_tokens" || evidence.RateBasis != pricing.RateBasis ||
		evidence.EffectiveDate != pricing.EffectiveDate || evidence.Derivation.Formula != pricing.Derivation ||
		!samePricingSources(evidence.Sources, pricing.SourceURLs) ||
		evidence.Derivation.ZeroPriceDimensions == nil ||
		!equalStrings(evidence.Derivation.ZeroPriceDimensions, pricing.ZeroPriceDimensions) ||
		evidence.Derivation.InputMicrosPerMillion != pricing.InputMicrosPerMillion ||
		evidence.Derivation.CacheReadMicrosPerMillion != pricing.CacheReadMicrosPerMillion ||
		evidence.Derivation.CacheWriteMicrosPerMillion != pricing.CacheWriteMicrosPerMillion ||
		evidence.Derivation.OutputMicrosPerMillion != pricing.OutputMicrosPerMillion {
		return fmt.Errorf("pricing evidence does not match the frozen suite")
	}
	parsed, err := time.Parse("2006-01-02", evidence.RetrievedDate)
	if err != nil || parsed.Format("2006-01-02") != evidence.RetrievedDate {
		return fmt.Errorf("pricing evidence retrieval date is invalid")
	}
	return nil
}

func samePricingSources(sources []pricingEvidenceSource, expected []string) bool {
	if len(sources) != len(expected) {
		return false
	}
	remaining := map[string]bool{}
	for _, source := range expected {
		remaining[source] = true
	}
	for _, source := range sources {
		if !remaining[source.URL] || len(source.Claim) == 0 {
			return false
		}
		delete(remaining, source.URL)
	}
	return len(remaining) == 0
}
