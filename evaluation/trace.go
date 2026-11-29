package evaluation

import (
	"context"
	"fmt"

	"github.com/domainry/domainry-foundation/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func startRunTrace(ctx context.Context, suite Suite, plan RunPlan, modelMode string) (context.Context, trace.Span) {
	summary := fmt.Sprintf("surface=%s mode=%s attempts=%d", suite.Surface, modelMode, plan.Attempts)
	return telemetry.StartUseCase(ctx, "evaluation.run",
		attribute.String("domainry.owner", "evaluation"),
		attribute.String("domainry.module", "evaluation"),
		attribute.String("domainry.operation.key", "evaluation.run"),
		attribute.String("domainry.operation.kind", "control"),
		attribute.String("domainry.span.kind", "agent"),
		attribute.String("domainry.evaluation.summary", summary),
	)
}

func finishRunTrace(span trace.Span, err error) {
	if span != nil {
		outcome := "completed"
		if err != nil {
			outcome = "failed"
		}
		span.SetAttributes(attribute.String("domainry.outcome", outcome))
	}
	telemetry.EndUseCase(span, err, "")
}

func startAttemptTrace(ctx context.Context, suite Suite, ref AttemptRef) (context.Context, trace.Span) {
	return telemetry.StartUseCase(ctx, "evaluation.attempt",
		attribute.String("domainry.owner", "evaluation"),
		attribute.String("domainry.module", "evaluation"),
		attribute.String("domainry.operation.key", "evaluation.attempt"),
		attribute.String("domainry.operation.kind", "control"),
		attribute.String("domainry.span.kind", "agent"),
		attribute.Int64("domainry.attempt", ref.Ordinal),
		attribute.String("gen_ai.system", suite.Model.Provider),
		attribute.String("gen_ai.request.model", suite.Model.Model),
	)
}

func finishAttemptTrace(span trace.Span, observation CaseObservation, err error) {
	if span != nil {
		outcome := observation.AgentStatus
		if outcome == "" {
			outcome = "failed"
		}
		span.SetAttributes(
			attribute.String("domainry.outcome", outcome),
			attribute.Int64("gen_ai.usage.input_tokens", observation.Usage.InputTokens),
			attribute.Int64("gen_ai.usage.output_tokens", observation.Usage.OutputTokens),
			attribute.Int64("gen_ai.usage.total_tokens", observation.Usage.InputTokens+observation.Usage.OutputTokens),
			attribute.Float64("gen_ai.usage.cost_usd", float64(observation.Usage.CostMicros)/1_000_000),
		)
		if observation.ErrorCode != "" {
			span.SetAttributes(attribute.String("domainry.error.code", observation.ErrorCode))
		}
	}
	telemetry.EndUseCase(span, err, "")
}

func startModelTrace(ctx context.Context, provider, model string, sequence int) trace.Span {
	_, span := telemetry.StartUseCase(ctx, "evaluation.model_call",
		attribute.String("domainry.owner", "evaluation"),
		attribute.String("domainry.module", "evaluation"),
		attribute.String("domainry.operation.key", "evaluation.model_call"),
		attribute.String("domainry.span.kind", "model"),
		attribute.Int("domainry.attempt", sequence),
		attribute.String("gen_ai.system", provider),
		attribute.String("gen_ai.operation.name", "responses"),
		attribute.String("gen_ai.request.model", model),
	)
	return span
}

func finishModelTrace(span trace.Span, status int, err error) {
	if span == nil {
		return
	}
	outcome := "success"
	if err != nil || status >= 400 || status == 0 {
		outcome = "failure"
		span.SetStatus(codes.Error, outcome)
	}
	span.SetAttributes(attribute.String("domainry.outcome", outcome))
	telemetry.EndUseCase(span, err, outcome)
}
