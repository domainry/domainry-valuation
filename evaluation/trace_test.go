package evaluation

import (
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestEvaluationTraceBuildsRunAttemptModelHierarchyWithoutPayloads(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		_ = provider.Shutdown(t.Context())
		otel.SetTracerProvider(previous)
	})

	suite := Suite{Surface: SurfaceWeb, Model: ModelSpec{Provider: "gateway", Model: "bounded-model"}}
	plan := RunPlan{Attempts: 2, ExecutionSlots: 1}
	runContext, runSpan := startRunTrace(t.Context(), suite, plan, ModelModeRecord)
	attemptContext, attemptSpan := startAttemptTrace(runContext, suite, AttemptRef{Ordinal: 1, Total: 2})
	modelSpan := startModelTrace(attemptContext, "gateway", "bounded-model", 1)
	finishModelTrace(modelSpan, 200, nil)
	finishAttemptTrace(attemptSpan, CaseObservation{AgentStatus: RunCompleted, Usage: Usage{InputTokens: 10, OutputTokens: 5, CostMicros: 20}}, nil)
	finishRunTrace(runSpan, nil)

	spans := recorder.Ended()
	if len(spans) != 3 {
		t.Fatalf("ended spans=%d want=3", len(spans))
	}
	model, attempt, run := spans[0], spans[1], spans[2]
	if model.Parent().SpanID() != attempt.SpanContext().SpanID() || attempt.Parent().SpanID() != run.SpanContext().SpanID() || model.SpanContext().TraceID() != run.SpanContext().TraceID() {
		t.Fatalf("trace hierarchy is broken: model=%s attempt=%s run=%s", model.Parent().SpanID(), attempt.Parent().SpanID(), run.SpanContext().SpanID())
	}
	for _, span := range spans {
		for _, item := range span.Attributes() {
			if item.Key == "gen_ai.prompt" || item.Key == "gen_ai.completion" || item.Key == "request.body" || item.Key == "response.body" {
				t.Fatalf("trace captured payload attribute %q", item.Key)
			}
		}
	}
}
