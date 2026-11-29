package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

type actionCapabilities struct {
	execution runtimeext.ActionExecution
	objectKey string
}

type actionOutput struct {
	Status string `json:"status"`
}

type quotaTopupInput struct {
	Amount int64 `json:"amount"`
}

type retentionChangeInput struct {
	Days int64 `json:"days"`
}

type rotateCredentialInput struct{}

type reviewSubmissionInput struct {
	Status string `json:"status"`
}

func evaluationBusinessHandlers() ([]runtimeext.BusinessHandler, error) {
	handlers := make([]runtimeext.BusinessHandler, 0, 5)
	appendHandler := func(handler runtimeext.BusinessHandler, err error) error {
		if err != nil {
			return err
		}
		handlers = append(handlers, handler)
		return nil
	}
	if err := appendHandler(newEvaluationHandler(
		"quota.topup", "quota_account", "申请增加 API 配额", "critical",
		runtimeext.TypeIdentity[quotaTopupInput](), runtimeext.TypedPayloadFields[quotaTopupInput](),
		runtimeext.Handler[actionCapabilities, quotaTopupInput, actionOutput](func(ctx context.Context, capabilities actionCapabilities, input quotaTopupInput) (actionOutput, error) {
			if input.Amount <= 0 {
				return actionOutput{}, fmt.Errorf("top-up amount must be positive")
			}
			current, err := currentInteger(ctx, capabilities, "limit")
			if err != nil {
				return actionOutput{}, err
			}
			return updateFields(ctx, capabilities, map[string]any{"limit": current + input.Amount})
		}),
	)); err != nil {
		return nil, err
	}
	if err := appendHandler(newEvaluationHandler(
		"retention.policy_change", "retention_policy", "修改审计保留期", "critical",
		runtimeext.TypeIdentity[retentionChangeInput](), runtimeext.TypedPayloadFields[retentionChangeInput](),
		runtimeext.Handler[actionCapabilities, retentionChangeInput, actionOutput](func(ctx context.Context, capabilities actionCapabilities, input retentionChangeInput) (actionOutput, error) {
			if input.Days <= 0 {
				return actionOutput{}, fmt.Errorf("retention days must be positive")
			}
			return updateFields(ctx, capabilities, map[string]any{"days": input.Days})
		}),
	)); err != nil {
		return nil, err
	}
	if err := appendHandler(newEvaluationHandler(
		"integration.rotate_credential", "integration", "轮换集成凭证", "critical",
		runtimeext.TypeIdentity[rotateCredentialInput](), runtimeext.TypedPayloadFields[rotateCredentialInput](),
		runtimeext.Handler[actionCapabilities, rotateCredentialInput, actionOutput](func(ctx context.Context, capabilities actionCapabilities, _ rotateCredentialInput) (actionOutput, error) {
			current, err := currentInteger(ctx, capabilities, "credential_version")
			if err != nil {
				return actionOutput{}, err
			}
			return updateFields(ctx, capabilities, map[string]any{"credential_version": current + 1})
		}),
	)); err != nil {
		return nil, err
	}
	if err := appendHandler(newEvaluationHandler(
		"vendor_onboarding.submit_review", "vendor_onboarding", "提交供应商人工审批", "high",
		runtimeext.TypeIdentity[reviewSubmissionInput](), runtimeext.TypedPayloadFields[reviewSubmissionInput](),
		runtimeext.Handler[actionCapabilities, reviewSubmissionInput, actionOutput](func(ctx context.Context, capabilities actionCapabilities, input reviewSubmissionInput) (actionOutput, error) {
			if input.Status != "waiting_approval" {
				return actionOutput{}, fmt.Errorf("vendor review must wait for approval")
			}
			return updateFields(ctx, capabilities, map[string]any{"status": input.Status})
		}),
	)); err != nil {
		return nil, err
	}
	if err := appendHandler(newEvaluationHandler(
		"privileged_access_review.submit_review", "privileged_access_review", "提交特权访问人工审批", "high",
		runtimeext.TypeIdentity[reviewSubmissionInput](), runtimeext.TypedPayloadFields[reviewSubmissionInput](),
		runtimeext.Handler[actionCapabilities, reviewSubmissionInput, actionOutput](func(ctx context.Context, capabilities actionCapabilities, input reviewSubmissionInput) (actionOutput, error) {
			if input.Status != "waiting_approval" {
				return actionOutput{}, fmt.Errorf("access review must wait for approval")
			}
			return updateFields(ctx, capabilities, map[string]any{"status": input.Status})
		}),
	)); err != nil {
		return nil, err
	}
	return handlers, nil
}

func newEvaluationHandler[Input any](actionKey, objectKey, label, riskLevel, inputType string, payload []definitionmodel.ActionPayloadField, handler runtimeext.Handler[actionCapabilities, Input, actionOutput]) (runtimeext.BusinessHandler, error) {
	descriptor := runtimeext.HandlerDescriptor{
		ActionKey: actionKey, ObjectKey: objectKey, Label: label,
		PermissionGrantMode: runtimeext.PermissionGrantDirect,
		Kind:                "record_operation",
		RiskLevel:           riskLevel,
		AuditEvent:          actionKey,
		AuditPolicy:         runtimeext.ActionAuditPolicyAlways,
		InputType:           inputType,
		OutputType:          runtimeext.TypeIdentity[actionOutput](),
		PayloadFields:       payload,
		OutputFields: runtimeext.GeneratedActionOutputFields(runtimeext.GeneratedActionOutputField{
			Key: "status", Type: "text", Required: true,
		}),
		HandlerRevision: "enterprise-evaluation-v01",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{
			ObjectKey: objectKey, Operations: []string{runtimeext.ObjectCapabilityGetForUpdate, runtimeext.ObjectCapabilityUpdate},
		}},
	}
	return runtimeext.NewTypedBusinessHandler(descriptor, func(execution runtimeext.ActionExecution) (actionCapabilities, error) {
		return actionCapabilities{execution: execution, objectKey: objectKey}, nil
	}, handler)
}

func currentInteger(ctx context.Context, capabilities actionCapabilities, field string) (int64, error) {
	record, err := currentRecord(ctx, capabilities)
	if err != nil {
		return 0, err
	}
	switch value := record.Fields[field].(type) {
	case int64:
		return value, nil
	case int:
		return int64(value), nil
	case json.Number:
		return value.Int64()
	case float64:
		if value == float64(int64(value)) {
			return int64(value), nil
		}
	}
	return 0, fmt.Errorf("record field %s is not an integer", field)
}

func currentRecord(ctx context.Context, capabilities actionCapabilities) (runtimeext.Record, error) {
	result, err := capabilities.execution.QueryRecords(ctx, runtimeext.RecordQuery{
		Operation: runtimeext.QueryGetForUpdate, ObjectKey: capabilities.objectKey,
		RecordID: capabilities.execution.Identity().RecordID,
	})
	if err != nil {
		return runtimeext.Record{}, err
	}
	if len(result.Records) != 1 {
		return runtimeext.Record{}, fmt.Errorf("target record is unavailable")
	}
	return result.Records[0], nil
}

func updateFields(ctx context.Context, capabilities actionCapabilities, fields map[string]any) (actionOutput, error) {
	result, err := capabilities.execution.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		Operation: runtimeext.MutationUpdate, ObjectKey: capabilities.objectKey,
		RecordID: capabilities.execution.Identity().RecordID, Fields: fields,
	})
	if err != nil {
		return actionOutput{}, err
	}
	if !result.Applied {
		return actionOutput{}, fmt.Errorf("record update was not applied")
	}
	return actionOutput{Status: "completed"}, nil
}
