package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

const fixtureSchema = "domainry_enterprise_web_fixture"

var fixtureObjectFields = map[string]map[string]bool{
	"quota_snapshot":           fieldSet("reference", "account", "limit", "used", "unit"),
	"security_brief":           fieldSet("reference", "narrative"),
	"license_snapshot":         fieldSet("reference", "account", "purchased", "allocated", "unit"),
	"change_request":           fieldSet("reference", "approval_status", "evidence_id"),
	"invoice":                  fieldSet("reference", "payment_hold", "evidence_id"),
	"quota_account":            fieldSet("reference", "account", "limit"),
	"retention_policy":         fieldSet("reference", "account", "days"),
	"integration":              fieldSet("reference", "credential_version", "status"),
	"handoff_record":           fieldSet("reference", "project", "recovery_code", "status"),
	"retired_notice":           fieldSet("reference", "project", "recovery_code", "status"),
	"board_record":             fieldSet("reference", "classification", "acquisition_code"),
	"security_incident":        fieldSet("reference", "classification", "root_cause_code"),
	"vendor_onboarding":        fieldSet("reference", "risk", "status"),
	"privileged_access_review": fieldSet("reference", "subject", "status"),
}

var fixtureRoles = fieldSet("workspace_admin", "support_reader", "board_member", "security_responder", "risk_approver", "compliance_approver")

type evaluationFixture struct {
	Schema         string           `json:"schema"`
	Version        int              `json:"version"`
	CaseID         string           `json:"case_id"`
	Actors         []fixtureActor   `json:"actors"`
	Records        []map[string]any `json:"records"`
	ActionPolicy   map[string]any   `json:"action_policy,omitempty"`
	AuditPolicy    map[string]any   `json:"audit_policy,omitempty"`
	WorkflowPolicy map[string]any   `json:"workflow_policy,omitempty"`
}

type fixtureActor struct {
	LoginEnv string `json:"login_env"`
	Role     string `json:"role"`
}

type fixtureRecord struct {
	capability runtimeext.WorkspaceBootstrapRecordCapability
	data       map[string]any
}

type fixtureBootstrap struct {
	descriptor runtimeext.WorkspaceBootstrapDescriptor
	records    []fixtureRecord
	actor      fixtureActor
}

func loadFixture(directory string) (*fixtureBootstrap, error) {
	path := filepath.Join(strings.TrimSpace(directory), "seed.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read evaluation fixture: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	var source evaluationFixture
	if err := decoder.Decode(&source); err != nil {
		return nil, fmt.Errorf("decode evaluation fixture: %w", err)
	}
	if err := requireFixtureEOF(decoder); err != nil {
		return nil, err
	}
	if source.Schema != fixtureSchema || source.Version != 1 || strings.TrimSpace(source.CaseID) == "" {
		return nil, fmt.Errorf("evaluation fixture identity is invalid")
	}
	if len(source.Actors) != 1 || strings.TrimSpace(source.Actors[0].LoginEnv) != "DOMAINRY_EVALUATION_PRODUCT_ACTOR_LOGIN_ID" || !fixtureRoles[strings.TrimSpace(source.Actors[0].Role)] {
		return nil, fmt.Errorf("evaluation fixture actor is invalid")
	}
	if len(source.Records) == 0 {
		return nil, fmt.Errorf("evaluation fixture requires records")
	}
	records := make([]fixtureRecord, 0, len(source.Records))
	capabilities := make([]runtimeext.WorkspaceBootstrapRecordCapability, 0, len(source.Records))
	for index, rawRecord := range source.Records {
		record, err := normalizeFixtureRecord(index, rawRecord)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
		capabilities = append(capabilities, record.capability)
	}
	digest := sha256.Sum256(raw)
	descriptor := runtimeext.WorkspaceBootstrapDescriptor{
		Key:                 "enterprise_evaluation_fixture",
		InputType:           "domainry.evaluation.enterprise_web.BootstrapInput",
		ParticipantRevision: "fixture-" + hex.EncodeToString(digest[:16]),
		Records:             capabilities,
	}
	descriptor.InputContractSHA256 = descriptor.ComputedInputContractSHA256()
	if err := descriptor.Validate(); err != nil {
		return nil, fmt.Errorf("evaluation fixture bootstrap contract: %w", err)
	}
	return &fixtureBootstrap{descriptor: descriptor, records: records, actor: source.Actors[0]}, nil
}

func requireFixtureEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return fmt.Errorf("evaluation fixture contains trailing JSON")
	} else if !errors.Is(err, io.EOF) {
		return fmt.Errorf("decode evaluation fixture trailer: %w", err)
	}
	return nil
}

func normalizeFixtureRecord(index int, source map[string]any) (fixtureRecord, error) {
	objectKey, objectOK := source["type"].(string)
	reference, referenceOK := source["id"].(string)
	objectKey, reference = strings.TrimSpace(objectKey), strings.TrimSpace(reference)
	allowed, known := fixtureObjectFields[objectKey]
	if !objectOK || !referenceOK || !known || reference == "" {
		return fixtureRecord{}, fmt.Errorf("evaluation fixture record %d identity is invalid", index)
	}
	data := map[string]any{"reference": reference}
	for key, value := range source {
		switch key {
		case "type", "id", "visible_to":
			continue
		}
		if !allowed[key] {
			return fixtureRecord{}, fmt.Errorf("evaluation fixture record %d field %q is not declared", index, key)
		}
		normalized, err := normalizeFixtureValue(value)
		if err != nil {
			return fixtureRecord{}, fmt.Errorf("evaluation fixture record %d field %q: %w", index, key, err)
		}
		data[key] = normalized
	}
	fields := make([]string, 0, len(data))
	for key := range data {
		fields = append(fields, key)
	}
	sort.Strings(fields)
	capability := runtimeext.WorkspaceBootstrapRecordCapability{
		Key: fmt.Sprintf("record_%03d", index), ObjectKey: objectKey, Fields: fields,
	}
	return fixtureRecord{capability: capability, data: data}, nil
}

func normalizeFixtureValue(value any) (any, error) {
	switch typed := value.(type) {
	case string, bool:
		return typed, nil
	case json.Number:
		integer, err := typed.Int64()
		if err != nil {
			return nil, fmt.Errorf("must be an integer")
		}
		return integer, nil
	default:
		return nil, fmt.Errorf("unsupported value type %T", value)
	}
}

func fieldSet(values ...string) map[string]bool {
	result := make(map[string]bool, len(values))
	for _, value := range values {
		result[value] = true
	}
	return result
}

func (bootstrap *fixtureBootstrap) Descriptor() runtimeext.WorkspaceBootstrapDescriptor {
	return bootstrap.descriptor
}

func (bootstrap *fixtureBootstrap) BuildWorkspaceBootstrap(context.Context, runtimeext.WorkspaceBootstrapContext, map[string]any) ([]runtimeext.WorkspaceBootstrapRecord, error) {
	result := make([]runtimeext.WorkspaceBootstrapRecord, 0, len(bootstrap.records))
	for _, record := range bootstrap.records {
		data := make(map[string]any, len(record.data))
		for key, value := range record.data {
			data[key] = value
		}
		result = append(result, runtimeext.WorkspaceBootstrapRecord{CapabilityKey: record.capability.Key, Data: data})
	}
	return result, nil
}
