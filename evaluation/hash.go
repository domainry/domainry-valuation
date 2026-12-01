package evaluation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

func hashJSON(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func DatasetSHA256(suite Suite) (string, error) {
	projection := struct {
		ID    string     `json:"id"`
		Split string     `json:"split"`
		Cases []CaseSpec `json:"cases"`
	}{ID: suite.ID, Split: suite.Split, Cases: suite.Cases}
	return hashJSON(projection)
}

func MethodSHA256(suite Suite) (string, error) {
	return methodSHA256(suite, RunnerContractVersion, modelTapeVersion)
}

func methodSHA256(suite Suite, runnerVersion, tapeVersion int) (string, error) {
	type agentMethod struct {
		ID, Kind, ArtifactSHA256, ProfileVersion, AdapterVersion string
		PublicArguments                                          []string
	}
	agents := make([]agentMethod, len(suite.Agents))
	for index, agent := range suite.Agents {
		agents[index] = agentMethod{
			ID: agent.ID, Kind: agent.Kind, ArtifactSHA256: agent.ArtifactSHA256,
			ProfileVersion: agent.ProfileVersion, AdapterVersion: agent.AdapterVersion,
			PublicArguments: append([]string(nil), agent.PublicArguments...),
		}
	}
	projection := struct {
		ScorerVersion              string
		SuiteContractVersion       int
		ObservationContractVersion int
		ReportContractVersion      int
		RunEvidenceContractVersion int
		RunnerContractVersion      int
		ModelTapeVersion           int
		ExecutionSchedule          string
		Surface                    string
		Repetitions                int
		Candidate, Baseline        string
		Model                      ModelSpec
		Budget                     Budget
		Pricing                    Pricing
		Agents                     []agentMethod
		Web                        *WebSpec
		Gates                      Gates
	}{
		ScorerVersion: suite.ScorerVersion, SuiteContractVersion: SuiteContractVersion, ObservationContractVersion: ObservationContractVersion,
		ReportContractVersion: ReportContractVersion, RunEvidenceContractVersion: RunEvidenceContractVersion, RunnerContractVersion: runnerVersion, ModelTapeVersion: tapeVersion,
		ExecutionSchedule: suite.ExecutionSchedule, Surface: suite.Surface,
		Repetitions: suite.Repetitions, Candidate: suite.Candidate, Baseline: suite.Baseline,
		Model: suite.Model, Budget: suite.Budget, Pricing: suite.Pricing, Agents: agents, Web: suite.Web, Gates: suite.Gates,
	}
	return hashJSON(projection)
}

func SealSuite(suite Suite) (Suite, error) {
	dataset, err := DatasetSHA256(suite)
	if err != nil {
		return suite, err
	}
	suite.DatasetSHA256 = dataset
	method, err := MethodSHA256(suite)
	if err != nil {
		return suite, err
	}
	suite.MethodSHA256 = method
	return suite, nil
}

// FreezeSuiteAssets resolves every suite-owned asset against base, rejects a
// previously recorded hash that no longer matches, and seals the dataset and
// method only after all artifacts have been pinned. Clearing an individual
// hash is therefore the explicit act that authorizes freezing a changed
// asset; ordinary resealing cannot silently bless drift.
func FreezeSuiteAssets(suite Suite, base string) (Suite, error) {
	if !pricingUnconfigured(suite.Pricing) {
		if !safeRelative(suite.Pricing.Evidence.Path) {
			return suite, fmt.Errorf("evaluation pricing evidence path is invalid")
		}
		path := resolvePath(base, suite.Pricing.Evidence.Path)
		if err := validatePricingEvidenceFile(path, suite); err != nil {
			return suite, err
		}
		digest, err := FileSHA256(path)
		if err != nil {
			return suite, fmt.Errorf("hash evaluation pricing evidence: %w", err)
		}
		if err = acceptFrozenDigest(suite.Pricing.Evidence.SHA256, digest, "pricing evidence"); err != nil {
			return suite, err
		}
		suite.Pricing.Evidence.SHA256 = digest
	}
	for index := range suite.Agents {
		agent := &suite.Agents[index]
		if !safeRelative(agent.Executable) {
			return suite, fmt.Errorf("evaluation Agent %q executable path is invalid", agent.ID)
		}
		digest, err := FileSHA256(resolvePath(base, agent.Executable))
		if err != nil {
			return suite, fmt.Errorf("hash evaluation Agent %q: %w", agent.ID, err)
		}
		if err = acceptFrozenDigest(agent.ArtifactSHA256, digest, "Agent "+agent.ID); err != nil {
			return suite, err
		}
		agent.ArtifactSHA256 = digest
	}
	for index := range suite.Cases {
		item := &suite.Cases[index]
		if !safeRelative(item.Repository.Path) || !safeRelative(item.Prompt.Path) || len(item.Verifier.Argv) == 0 || !safeRelative(item.Verifier.Argv[0]) {
			return suite, fmt.Errorf("evaluation case %q asset path is invalid", item.ID)
		}
		repositoryDigest, err := TreeSHA256(resolvePath(base, item.Repository.Path))
		if err != nil {
			return suite, fmt.Errorf("hash evaluation case %q repository: %w", item.ID, err)
		}
		if err = acceptFrozenDigest(item.Repository.SHA256, repositoryDigest, "case "+item.ID+" repository"); err != nil {
			return suite, err
		}
		item.Repository.SHA256 = repositoryDigest
		promptDigest, err := FileSHA256(resolvePath(base, item.Prompt.Path))
		if err != nil {
			return suite, fmt.Errorf("hash evaluation case %q prompt: %w", item.ID, err)
		}
		if err = acceptFrozenDigest(item.Prompt.SHA256, promptDigest, "case "+item.ID+" prompt"); err != nil {
			return suite, err
		}
		item.Prompt.SHA256 = promptDigest
		verifierDigest, err := FileSHA256(resolvePath(base, item.Verifier.Argv[0]))
		if err != nil {
			return suite, fmt.Errorf("hash evaluation case %q verifier: %w", item.ID, err)
		}
		if err = acceptFrozenDigest(item.Verifier.ArtifactSHA256, verifierDigest, "case "+item.ID+" verifier"); err != nil {
			return suite, err
		}
		item.Verifier.ArtifactSHA256 = verifierDigest
		if item.WebExpectation != nil {
			if !safeRelative(item.WebExpectation.Path) {
				return suite, fmt.Errorf("evaluation case %q Web expectation path is invalid", item.ID)
			}
			expectationDigest, expectationErr := FileSHA256(resolvePath(base, item.WebExpectation.Path))
			if expectationErr != nil {
				return suite, fmt.Errorf("hash evaluation case %q Web expectation: %w", item.ID, expectationErr)
			}
			if err = acceptFrozenDigest(item.WebExpectation.SHA256, expectationDigest, "case "+item.ID+" Web expectation"); err != nil {
				return suite, err
			}
			item.WebExpectation.SHA256 = expectationDigest
		}
		for name, input := range item.WebInputs {
			if !identifier.MatchString(name) || !safeRelative(input.Path) {
				return suite, fmt.Errorf("evaluation case %q Web input %q path is invalid", item.ID, name)
			}
			inputPath := resolvePath(base, input.Path)
			if _, inputErr := readWebInputFile(inputPath); inputErr != nil {
				return suite, fmt.Errorf("read evaluation case %q Web input %q: %w", item.ID, name, inputErr)
			}
			inputDigest, inputErr := FileSHA256(inputPath)
			if inputErr != nil {
				return suite, fmt.Errorf("hash evaluation case %q Web input %q: %w", item.ID, name, inputErr)
			}
			if err = acceptFrozenDigest(input.SHA256, inputDigest, "case "+item.ID+" Web input "+name); err != nil {
				return suite, err
			}
			input.SHA256 = inputDigest
			item.WebInputs[name] = input
		}
	}
	sealed, err := SealSuite(suite)
	if err != nil {
		return suite, err
	}
	if err = ValidateSuite(sealed); err != nil {
		return suite, err
	}
	return sealed, nil
}

func acceptFrozenDigest(recorded, actual, label string) error {
	if recorded != "" && recorded != actual {
		return fmt.Errorf("evaluation %s hash drifted; clear its recorded hash to freeze an intentional change", label)
	}
	return nil
}

func SuiteSHA256(suite Suite) (string, error) { return hashJSON(suite) }

func SealObservation(observation CaseObservation) (CaseObservation, error) {
	observation.EvidenceSHA256 = ""
	digest, err := hashJSON(observation)
	if err != nil {
		return observation, err
	}
	observation.EvidenceSHA256 = digest
	return observation, nil
}

func sealReport(report Report) (Report, error) {
	report.EvidenceSHA256 = ""
	digest, err := hashJSON(report)
	if err != nil {
		return report, err
	}
	report.EvidenceSHA256 = digest
	return report, nil
}
