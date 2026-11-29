package evaluation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
		ScorerVersion       string
		Candidate, Baseline string
		Model               ModelSpec
		Budget              Budget
		Pricing             Pricing
		Agents              []agentMethod
		Gates               Gates
	}{suite.ScorerVersion, suite.Candidate, suite.Baseline, suite.Model, suite.Budget, suite.Pricing, agents, suite.Gates}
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
