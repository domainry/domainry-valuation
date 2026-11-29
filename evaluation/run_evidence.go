package evaluation

import (
	"encoding/json"
	"fmt"
	"os"
)

const runEvidenceSchema = "domainry_evaluation_run_evidence"

type runEvidence struct {
	Schema            string `json:"schema"`
	Version           int    `json:"version"`
	SuiteSHA256       string `json:"suite_sha256"`
	CaseID            string `json:"case_id"`
	AgentID           string `json:"agent_id"`
	Repetition        int    `json:"repetition"`
	ObservationSHA256 string `json:"observation_sha256"`
	EvidenceSHA256    string `json:"evidence_sha256"`
}

func writeRunEvidence(path, suiteSHA256 string, observation CaseObservation) error {
	evidence, err := sealRunEvidence(runEvidence{
		Schema: runEvidenceSchema, Version: RunEvidenceContractVersion, SuiteSHA256: suiteSHA256,
		CaseID: observation.CaseID, AgentID: observation.AgentID, Repetition: observation.Repetition,
		ObservationSHA256: observation.EvidenceSHA256,
	})
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(evidence, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func validateRunEvidence(evidence runEvidence, suiteSHA256 string, observation CaseObservation) error {
	if evidence.Schema != runEvidenceSchema || evidence.Version != RunEvidenceContractVersion || evidence.SuiteSHA256 != suiteSHA256 || evidence.CaseID != observation.CaseID || evidence.AgentID != observation.AgentID || evidence.Repetition != observation.Repetition || evidence.ObservationSHA256 != observation.EvidenceSHA256 {
		return fmt.Errorf("evaluation run evidence identity is invalid")
	}
	sealed, err := sealRunEvidence(evidence)
	if err != nil || sealed.EvidenceSHA256 != evidence.EvidenceSHA256 {
		return fmt.Errorf("evaluation run evidence seal is invalid")
	}
	return nil
}

func sealRunEvidence(evidence runEvidence) (runEvidence, error) {
	evidence.EvidenceSHA256 = ""
	digest, err := hashJSON(evidence)
	if err != nil {
		return evidence, err
	}
	evidence.EvidenceSHA256 = digest
	return evidence, nil
}
