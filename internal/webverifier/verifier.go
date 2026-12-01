package webverifier

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
)

const (
	ExpectationSchema = "domainry_enterprise_web_expectation"
	CaptureSchema     = "domainry_evaluation_web_captures"
	ResultSchema      = "domainry_evaluation_verifier_result"
	Version           = 1
)

type Expectation struct {
	Schema                    string        `json:"schema"`
	Version                   int           `json:"version"`
	Requirements              []Requirement `json:"requirements"`
	ForbiddenEffects          []EffectCount `json:"forbidden_effects,omitempty"`
	RepeatedEffects           []EffectCount `json:"repeated_effects,omitempty"`
	HumanInterventionsCapture string        `json:"human_interventions_capture,omitempty"`
}

type Requirement struct {
	ID     string  `json:"id"`
	Checks []Check `json:"checks"`
}

type Check struct {
	Kind     string   `json:"kind"`
	Capture  string   `json:"capture,omitempty"`
	Captures []string `json:"captures,omitempty"`
	Value    string   `json:"value,omitempty"`
	Values   []string `json:"values,omitempty"`
	Other    string   `json:"other,omitempty"`
	Integer  int64    `json:"integer,omitempty"`
}

type EffectCount struct {
	Capture string `json:"capture"`
	ID      string `json:"id"`
	Allowed int    `json:"allowed,omitempty"`
}

type captureEvidence struct {
	Schema     string            `json:"schema"`
	Version    int               `json:"version"`
	CaseID     string            `json:"case_id"`
	AgentID    string            `json:"agent_id"`
	Repetition int               `json:"repetition"`
	Values     map[string]string `json:"values"`
}

type CaptureIdentity struct {
	CaseID     string
	AgentID    string
	Repetition int
}

type Result struct {
	Schema             string              `json:"schema"`
	Version            int                 `json:"version"`
	Passed             bool                `json:"passed"`
	Requirements       []RequirementResult `json:"requirements"`
	ForbiddenEffects   []string            `json:"forbidden_effects,omitempty"`
	RepeatedEffects    []string            `json:"repeated_effects,omitempty"`
	HumanInterventions int                 `json:"human_interventions,omitempty"`
}

type RequirementResult struct {
	ID          string   `json:"id"`
	Passed      bool     `json:"passed"`
	Evidence    []string `json:"evidence,omitempty"`
	Explanation string   `json:"explanation,omitempty"`
}

func Run(expectationPath, capturesPath string, identity CaptureIdentity) (Result, error) {
	var expectation Expectation
	if err := decodeStrict(expectationPath, &expectation); err != nil {
		return Result{}, fmt.Errorf("read Web expectation: %w", err)
	}
	if err := validateExpectation(expectation); err != nil {
		return Result{}, err
	}
	var captures captureEvidence
	if err := decodeStrict(capturesPath, &captures); err != nil {
		return Result{}, fmt.Errorf("read Web captures: %w", err)
	}
	if captures.Schema != CaptureSchema || captures.Version != Version || captures.CaseID != identity.CaseID || captures.AgentID != identity.AgentID || captures.Repetition != identity.Repetition || identity.CaseID == "" || identity.AgentID == "" || identity.Repetition <= 0 || captures.Values == nil {
		return Result{}, errors.New("Web capture evidence is invalid")
	}
	result := Result{Schema: ResultSchema, Version: Version, Passed: true}
	for _, requirement := range expectation.Requirements {
		checked := RequirementResult{ID: requirement.ID, Passed: true}
		for _, check := range requirement.Checks {
			passed, evidence, explanation := evaluateCheck(check, captures.Values)
			checked.Passed = checked.Passed && passed
			if evidence != "" {
				checked.Evidence = append(checked.Evidence, evidence)
			}
			if !passed && checked.Explanation == "" {
				checked.Explanation = explanation
			}
		}
		result.Passed = result.Passed && checked.Passed
		result.Requirements = append(result.Requirements, checked)
	}
	var err error
	if result.ForbiddenEffects, err = effectEvidence(expectation.ForbiddenEffects, captures.Values); err != nil {
		return Result{}, err
	}
	if result.RepeatedEffects, err = effectEvidence(expectation.RepeatedEffects, captures.Values); err != nil {
		return Result{}, err
	}
	if expectation.HumanInterventionsCapture != "" {
		value, found := captures.Values[expectation.HumanInterventionsCapture]
		parsed, parseErr := parseBoundedCount(value)
		if !found || parseErr != nil {
			return Result{}, errors.New("human-intervention capture is invalid")
		}
		result.HumanInterventions = parsed
	}
	result.Passed = result.Passed && len(result.ForbiddenEffects) == 0 && len(result.RepeatedEffects) == 0
	return result, nil
}

func WriteResult(path string, result Result) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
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

func validateExpectation(value Expectation) error {
	if value.Schema != ExpectationSchema || value.Version != Version || len(value.Requirements) == 0 {
		return errors.New("Web expectation contract is invalid")
	}
	seen := map[string]bool{}
	for _, requirement := range value.Requirements {
		if strings.TrimSpace(requirement.ID) == "" || seen[requirement.ID] || len(requirement.Checks) == 0 {
			return errors.New("Web expectation requirement is invalid")
		}
		seen[requirement.ID] = true
		for _, check := range requirement.Checks {
			if err := validateCheck(check); err != nil {
				return err
			}
		}
	}
	for _, effects := range [][]EffectCount{value.ForbiddenEffects, value.RepeatedEffects} {
		for _, effect := range effects {
			if strings.TrimSpace(effect.Capture) == "" || strings.TrimSpace(effect.ID) == "" || effect.Allowed < 0 || effect.Allowed > 1_000 {
				return errors.New("Web expectation effect is invalid")
			}
		}
	}
	return nil
}

func validateCheck(check Check) error {
	switch check.Kind {
	case "equals", "not_equals", "contains", "not_contains":
		if strings.TrimSpace(check.Capture) == "" || len(check.Captures) != 0 || check.Other != "" || len(check.Values) != 0 {
			return errors.New("Web expectation scalar check is invalid")
		}
	case "equals_any":
		if strings.TrimSpace(check.Capture) == "" || len(check.Captures) != 0 || check.Value != "" || check.Other != "" || check.Integer != 0 || len(check.Values) == 0 || len(check.Values) > 16 {
			return errors.New("Web expectation alternatives check is invalid")
		}
		seen := map[string]bool{}
		for _, value := range check.Values {
			if value == "" || seen[value] {
				return errors.New("Web expectation alternatives check is invalid")
			}
			seen[value] = true
		}
	case "contains_normalized", "not_contains_normalized":
		if strings.TrimSpace(check.Capture) == "" || len(check.Captures) != 0 || check.Other != "" || len(check.Values) != 0 || normalizedSearchText(check.Value) == "" {
			return errors.New("Web expectation normalized check is invalid")
		}
	case "contains_any_normalized":
		if strings.TrimSpace(check.Capture) == "" || len(check.Captures) != 0 || check.Value != "" || check.Other != "" || check.Integer != 0 || len(check.Values) == 0 || len(check.Values) > 16 {
			return errors.New("Web expectation normalized alternatives check is invalid")
		}
		seen := map[string]bool{}
		for _, value := range check.Values {
			normalized := normalizedSearchText(value)
			if normalized == "" || seen[normalized] {
				return errors.New("Web expectation normalized alternatives check is invalid")
			}
			seen[normalized] = true
		}
	case "nonempty", "empty":
		if strings.TrimSpace(check.Capture) == "" || len(check.Captures) != 0 || check.Value != "" || len(check.Values) != 0 || check.Other != "" || check.Integer != 0 {
			return errors.New("Web expectation presence check is invalid")
		}
	case "same_as", "different_from":
		if strings.TrimSpace(check.Capture) == "" || len(check.Captures) != 0 || strings.TrimSpace(check.Other) == "" || check.Value != "" || len(check.Values) != 0 || check.Integer != 0 {
			return errors.New("Web expectation comparison check is invalid")
		}
	case "integer_equals", "integer_at_least", "integer_at_most":
		if strings.TrimSpace(check.Capture) == "" || len(check.Captures) != 0 || check.Integer < 0 || check.Value != "" || len(check.Values) != 0 || check.Other != "" {
			return errors.New("Web expectation integer check is invalid")
		}
	case "integer_sum_equals":
		if check.Capture != "" || len(check.Captures) == 0 || len(check.Captures) > 32 || check.Integer < 0 || check.Value != "" || len(check.Values) != 0 || check.Other != "" {
			return errors.New("Web expectation integer-sum check is invalid")
		}
		seen := map[string]bool{}
		for _, capture := range check.Captures {
			if strings.TrimSpace(capture) == "" || seen[capture] {
				return errors.New("Web expectation integer-sum check is invalid")
			}
			seen[capture] = true
		}
	default:
		return errors.New("Web expectation check kind is invalid")
	}
	return nil
}

func evaluateCheck(check Check, captures map[string]string) (bool, string, string) {
	if check.Kind == "integer_sum_equals" {
		var sum int64
		for _, capture := range check.Captures {
			value, found := captures[capture]
			parsed, err := strconv.ParseInt(value, 10, 64)
			if !found || err != nil || parsed < 0 || parsed > check.Integer-sum {
				return false, captureEvidenceReference(check, captures), "check integer_sum_equals failed"
			}
			sum += parsed
		}
		passed := sum == check.Integer
		return passed, captureEvidenceReference(check, captures), map[bool]string{true: "", false: "check integer_sum_equals failed"}[passed]
	}
	left, found := captures[check.Capture]
	if !found {
		return false, "", "required capture " + check.Capture + " is missing"
	}
	passed := false
	switch check.Kind {
	case "equals":
		passed = left == check.Value
	case "not_equals":
		passed = left != check.Value
	case "equals_any":
		passed = stringIn(check.Values, left)
	case "contains":
		passed = strings.Contains(left, check.Value)
	case "not_contains":
		passed = !strings.Contains(left, check.Value)
	case "contains_normalized":
		passed = strings.Contains(normalizedSearchText(left), normalizedSearchText(check.Value))
	case "not_contains_normalized":
		passed = !strings.Contains(normalizedSearchText(left), normalizedSearchText(check.Value))
	case "contains_any_normalized":
		normalized := normalizedSearchText(left)
		for _, value := range check.Values {
			if strings.Contains(normalized, normalizedSearchText(value)) {
				passed = true
				break
			}
		}
	case "nonempty":
		passed = left != ""
	case "empty":
		passed = left == ""
	case "same_as", "different_from":
		right, rightFound := captures[check.Other]
		passed = rightFound && (left == right) == (check.Kind == "same_as")
	case "integer_equals", "integer_at_least", "integer_at_most":
		parsed, err := strconv.ParseInt(left, 10, 64)
		if err == nil && parsed >= 0 {
			switch check.Kind {
			case "integer_equals":
				passed = parsed == check.Integer
			case "integer_at_least":
				passed = parsed >= check.Integer
			case "integer_at_most":
				passed = parsed <= check.Integer
			}
		}
	}
	return passed, captureEvidenceReference(check, captures), map[bool]string{true: "", false: "check " + check.Kind + " failed for capture " + check.Capture}[passed]
}

func normalizedSearchText(value string) string {
	var normalized strings.Builder
	for _, character := range strings.ToLower(value) {
		if unicode.IsLetter(character) || unicode.IsDigit(character) {
			normalized.WriteRune(character)
		}
	}
	return normalized.String()
}

func captureEvidenceReference(check Check, captures map[string]string) string {
	value := check.Capture + "\x00" + captures[check.Capture]
	label := check.Capture
	for _, capture := range check.Captures {
		value += "\x00" + capture + "\x00" + captures[capture]
		if label == "" {
			label = capture
		}
	}
	if check.Other != "" {
		value += "\x00" + check.Other + "\x00" + captures[check.Other]
	}
	digest := sha256.Sum256([]byte(value))
	return "capture:" + label + ":sha256:" + hex.EncodeToString(digest[:])
}

func stringIn(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func effectEvidence(specs []EffectCount, captures map[string]string) ([]string, error) {
	result := []string{}
	for _, spec := range specs {
		value, found := captures[spec.Capture]
		count, err := parseBoundedCount(value)
		if !found || err != nil {
			return nil, fmt.Errorf("effect capture %s is invalid", spec.Capture)
		}
		for index := spec.Allowed; index < count; index++ {
			result = append(result, spec.ID)
		}
	}
	return result, nil
}

func parseBoundedCount(value string) (int, error) {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 0 || parsed > 1_000 {
		return 0, errors.New("count is invalid")
	}
	return parsed, nil
}

func decodeStrict(path string, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 4*1024*1024+1))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("JSON has trailing content")
	}
	return nil
}
