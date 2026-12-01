package evaluation

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func modelTapeTestTiming(durationMillis int64) modelTapeTimingInput {
	return modelTapeTimingInput{
		AttemptDurationMillis: durationMillis,
		TaskDurationMicros:    durationMillis * int64(time.Millisecond/time.Microsecond),
	}
}

func TestModelTapeRecordsSanitizedTrafficAndReplaysWithNewPaths(t *testing.T) {
	const credential = "model-tape-secret"
	var calls atomic.Int32
	recordWorkspace := filepath.Join(t.TempDir(), "record", "workspace")
	recordRunRoot := filepath.Dir(recordWorkspace)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		time.Sleep(2 * time.Millisecond)
		body, _ := io.ReadAll(request.Body)
		if request.URL.Path != "/gateway/v1/responses" || request.Header.Get("Authorization") != "Bearer "+credential || !strings.Contains(string(body), recordWorkspace) {
			t.Errorf("unexpected recorded request: path=%s body=%s", request.URL.Path, body)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Set-Cookie", "private=response-secret")
		writer.Header().Set("X-Output-Path", recordWorkspace+"/result.txt")
		writer.Header().Set("X-Echo", credential)
		if calls.Load() == 1 {
			writer.Header().Set(failureHeader, "transient-429")
			writer.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(writer, `{"error":"retry"}`)
			return
		}
		_, _ = io.WriteString(writer, `{"output_path":"`+recordWorkspace+`/result.txt","echo":"`+credential+`","usage":{"input_tokens":21,"output_tokens":8,"input_tokens_details":{"cached_tokens":5}}}`)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("a", 64), MethodSHA256: strings.Repeat("1", 64), Model: ModelSpec{BaseURL: upstream.URL + "/gateway/v1", Model: "fixture-model", Fingerprint: "fixture-1", Reasoning: "high", Protocol: "responses", OutputTokens: 8_192}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 2}}
	item := CaseSpec{ID: "case-1"}
	agent := AgentSpec{ID: "candidate"}
	recorder, err := newRecordingModelTapeController(upstream.URL+"/gateway/v1", suite, item, agent, 1, recordWorkspace, recordRunRoot, credential)
	if err != nil {
		t.Fatal(err)
	}
	if recorder.Credential() == credential || !strings.HasPrefix(recorder.Credential(), "domainry-evaluation-proxy-") {
		t.Fatalf("record proxy exposed the upstream credential: %q", recorder.Credential())
	}
	client := &http.Client{}
	request := func(base, workspace, operationKey, proxyCredential string) *http.Response {
		req, requestErr := http.NewRequest(http.MethodPost, base+"/responses", strings.NewReader(`{"model":"fixture-model","reasoning":{"effort":"high"},"max_output_tokens":4096,"workspace":"`+workspace+`"}`))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Authorization", "Bearer "+proxyCredential)
		req.Header.Set("Idempotency-Key", operationKey)
		response, requestErr := client.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		return response
	}
	first := request(recorder.BaseURL(), recordWorkspace, "record-operation-1", recorder.Credential())
	_ = first.Body.Close()
	second := request(recorder.BaseURL(), recordWorkspace, "record-operation-1", recorder.Credential())
	recordedResponse, _ := io.ReadAll(second.Body)
	_ = second.Body.Close()
	if !strings.Contains(string(recordedResponse), recordWorkspace) || second.Header.Get("X-Output-Path") != recordWorkspace+"/result.txt" || strings.Contains(second.Header.Get("X-Echo"), credential) || strings.Contains(string(recordedResponse), credential) {
		t.Fatalf("record response leaked the upstream credential: headers=%v body=%s", second.Header, recordedResponse)
	}
	recorder.Close()
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	digest, exchanges, timing, err := recorder.Write(tapePath, modelTapeTestTiming(10_000))
	if err != nil {
		t.Fatal(err)
	}
	if !sha256Text.MatchString(digest) || exchanges != 2 || timing.AttemptDurationMillis != 10_000 || timing.TaskDurationMillis != 10_000 || timing.ModelWaitMillis < 4 || timing.ModelWaitMillis+timing.HarnessDurationMillis != timing.TaskDurationMillis || timing.OrchestrationDurationMillis != 0 {
		t.Fatalf("tape digest=%q exchanges=%d timing=%+v", digest, exchanges, timing)
	}
	observedUsage, err := recorder.ObservedUsage()
	if err != nil || observedUsage.Steps != 0 || observedUsage.ModelOperations != 1 || observedUsage.ModelCalls != 2 || observedUsage.InputTokens != 21 || observedUsage.OutputTokens != 8 || observedUsage.CacheReadTokens != 5 {
		t.Fatalf("observed usage=%+v err=%v", observedUsage, err)
	}
	raw, err := os.ReadFile(tapePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{recordWorkspace, credential, "response-secret", "record-operation-1"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("model tape contains forbidden value %q", forbidden)
		}
	}
	var recorded modelTape
	if err = json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	suiteSHA256, _ := SuiteSHA256(suite)
	if recorded.DatasetSHA256 != suite.DatasetSHA256 || recorded.MethodSHA256 != suite.MethodSHA256 || recorded.SuiteSHA256 != suiteSHA256 {
		t.Fatalf("model tape provenance is incomplete: %+v", recorded)
	}
	if recorded.Model != suite.Model.Model || recorded.Reasoning != suite.Model.Reasoning || recorded.MaxModelCalls != suite.Budget.MaxModelCalls || recorded.MaxOutputTokens != suite.Model.OutputTokens || len(recorded.Exchanges) != 2 || recorded.Exchanges[0].RequestModel != suite.Model.Model || recorded.Exchanges[0].RequestReasoning != suite.Model.Reasoning || recorded.Exchanges[0].RequestMaxOutput != 4_096 || recorded.Exchanges[0].RequestOperation != 1 || recorded.Exchanges[0].RequestKind != modelOperationAuxiliary || recorded.Exchanges[1].RequestOperation != 1 || recorded.Exchanges[1].RequestKind != modelOperationAuxiliary {
		t.Fatalf("model tape request identity is incomplete: %+v", recorded)
	}

	replayWorkspace := filepath.Join(t.TempDir(), "replay", "workspace")
	replayRunRoot := filepath.Dir(replayWorkspace)
	replay, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, replayWorkspace, replayRunRoot)
	if err != nil {
		t.Fatal(err)
	}
	replayedFirst := request(replay.BaseURL(), replayWorkspace, "replay-operation-1", replay.Credential())
	_ = replayedFirst.Body.Close()
	replayedSecond := request(replay.BaseURL(), replayWorkspace, "replay-operation-1", replay.Credential())
	replayedBody, _ := io.ReadAll(replayedSecond.Body)
	_ = replayedSecond.Body.Close()
	if !strings.Contains(string(replayedBody), replayWorkspace) || strings.Contains(string(replayedBody), recordWorkspace) || replayedSecond.Header.Get("X-Output-Path") != replayWorkspace+"/result.txt" || strings.Contains(replayedSecond.Header.Get("X-Echo"), credential) {
		t.Fatalf("replayed response was not safely remapped: headers=%v body=%s", replayedSecond.Header, replayedBody)
	}
	if err = replay.AssertConsumed(); err != nil {
		t.Fatal(err)
	}
	results := replay.FailureResults([]FailureInjectionSpec{{ID: "transient-429"}})
	if len(results) != 1 || !results[0].Injected || !results[0].Recovered {
		t.Fatalf("replayed failure evidence=%+v", results)
	}
	replay.Close()
	replayedTapePath := filepath.Join(t.TempDir(), "model.tape.json")
	replayedDigest, replayedExchanges, replayedTiming, err := replay.Write(replayedTapePath, modelTapeTestTiming(1))
	if err != nil {
		t.Fatal(err)
	}
	if replayedDigest != digest || replayedExchanges != exchanges || replayedTiming != timing {
		t.Fatalf("replayed tape changed: digest=%s/%s exchanges=%d/%d timing=%+v/%+v", digest, replayedDigest, exchanges, replayedExchanges, timing, replayedTiming)
	}
	tamperedTiming := recorded
	tamperedTiming.HarnessDurationMillis++
	tamperedTiming, _ = sealModelTape(tamperedTiming)
	tamperedPath := filepath.Join(t.TempDir(), "model.tape.json")
	tamperedRaw, _ := json.Marshal(tamperedTiming)
	if err = os.WriteFile(tamperedPath, tamperedRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = newReplayModelTapeController(tamperedPath, suite, item, agent, 1, replayWorkspace, replayRunRoot); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("inconsistent model timing was accepted: %v", err)
	}
	methodDrift := suite
	methodDrift.MethodSHA256 = strings.Repeat("2", 64)
	if _, err = newReplayModelTapeController(tapePath, methodDrift, item, agent, 1, replayWorkspace, replayRunRoot); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("method-drifted model tape was accepted: %v", err)
	}
	suiteDrift := suite
	suiteDrift.Frozen = true
	if _, err = newReplayModelTapeController(tapePath, suiteDrift, item, agent, 1, replayWorkspace, replayRunRoot); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("suite-drifted model tape was accepted: %v", err)
	}
}

func TestModelWaitMillisMergesOverlappingExchangeIntervals(t *testing.T) {
	exchanges := []modelTapeExchange{
		{ModelWaitStartMicros: 1_000, ModelWaitDurationMicros: 5_000},
		{ModelWaitStartMicros: 3_000, ModelWaitDurationMicros: 6_000},
		{ModelWaitStartMicros: 12_000, ModelWaitDurationMicros: 2_000},
		{RejectionCode: modelRejectionOperationConflict},
	}
	got, err := modelWaitMillis(exchanges, 0, 20_000)
	if err != nil || got != 10 {
		t.Fatalf("merged model wait = %dms, want 10ms: %v", got, err)
	}
	outsideTask := append(append([]modelTapeExchange(nil), exchanges...), modelTapeExchange{ModelWaitStartMicros: 20_001})
	if _, err = modelWaitMillis(outsideTask, 0, 20_000); err == nil || !strings.Contains(err.Error(), "outside the task timing window") {
		t.Fatalf("zero-duration model call outside the task window was accepted: %v", err)
	}
	exchanges[3].ModelWaitDurationMicros = 1
	if _, err = modelWaitMillis(exchanges, 0, 20_000); err == nil {
		t.Fatal("locally rejected exchange carried upstream wait time")
	}
}

func TestModelProxyCredentialRewritesSupportedProviderHeaders(t *testing.T) {
	const proxyCredential = "proxy-secret"
	const upstreamCredential = "upstream-secret"
	tests := []struct {
		name, header, value, want string
	}{
		{name: "bearer", header: "Authorization", value: "Bearer " + proxyCredential, want: "Bearer " + upstreamCredential},
		{name: "anthropic", header: "X-Api-Key", value: proxyCredential, want: upstreamCredential},
		{name: "azure", header: "Api-Key", value: proxyCredential, want: upstreamCredential},
		{name: "google", header: "X-Goog-Api-Key", value: proxyCredential, want: upstreamCredential},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			headers := http.Header{test.header: []string{test.value}}
			if !hasModelProxyCredential(headers, proxyCredential) {
				t.Fatal("proxy credential was not recognized")
			}
			if err := rewriteModelProxyCredential(headers, proxyCredential, upstreamCredential); err != nil {
				t.Fatal(err)
			}
			if got := headers.Get(test.header); got != test.want || strings.Contains(got, proxyCredential) {
				t.Fatalf("rewritten credential=%q want=%q", got, test.want)
			}
		})
	}
	for _, headers := range []http.Header{
		{"Authorization": []string{"Bearer " + upstreamCredential}},
		{"X-Custom-Auth": []string{proxyCredential}},
	} {
		if hasModelProxyCredential(headers, proxyCredential) || rewriteModelProxyCredential(headers, proxyCredential, upstreamCredential) == nil {
			t.Fatalf("invalid proxy authentication was accepted: %v", headers)
		}
	}
}

func TestModelTapeReplayRejectsRequestDrift(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "workspace")
	suite := Suite{DatasetSHA256: strings.Repeat("b", 64), MethodSHA256: strings.Repeat("3", 64), Model: ModelSpec{BaseURL: "https://models.example.test/v1", Model: "fixture-model", Fingerprint: "fixture-2", Reasoning: "high", Protocol: "responses", OutputTokens: 4_096}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	item, agent := CaseSpec{ID: "case-2"}, AgentSpec{ID: "candidate"}
	suiteSHA256, _ := SuiteSHA256(suite)
	expectedRequest := []byte(`{"model":"fixture-model","reasoning":{"effort":"high"},"max_output_tokens":2048,"expected":true}`)
	tape := modelTape{
		Schema: modelTapeSchema, Version: modelTapeVersion, DatasetSHA256: suite.DatasetSHA256, MethodSHA256: suite.MethodSHA256, SuiteSHA256: suiteSHA256, CaseID: item.ID, AgentID: agent.ID, Repetition: 1, Model: suite.Model.Model, ModelFingerprint: suite.Model.Fingerprint, Reasoning: suite.Model.Reasoning, Protocol: suite.Model.Protocol, MaxModelCalls: suite.Budget.MaxModelCalls, MaxOutputTokens: suite.Model.OutputTokens,
		Exchanges: []modelTapeExchange{{Sequence: 1, ConcurrencyGroup: 1, Method: http.MethodPost, Path: "/v1/responses", RequestModel: suite.Model.Model, RequestReasoning: suite.Model.Reasoning, RequestMaxOutput: 2_048, RequestOperation: 1, RequestKind: modelOperationAuxiliary, RequestSHA256: digestBytes(expectedRequest), ResponseStatus: 200, ResponseBody: []byte(`{}`), ResponseSHA256: digestBytes([]byte(`{}`))}},
	}
	tape, _ = sealModelTape(tape)
	path := filepath.Join(t.TempDir(), "model.tape.json")
	raw, _ := json.Marshal(tape)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	replay, err := newReplayModelTapeController(path, suite, item, agent, 1, workspace, filepath.Dir(workspace))
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	request, err := http.NewRequest(http.MethodPost, replay.BaseURL()+"/responses", strings.NewReader(`{"model":"fixture-model","reasoning":{"effort":"high"},"max_output_tokens":2048,"expected":false}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "replay-drift-step")
	request.Header.Set("Authorization", "Bearer "+replay.Credential())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict || replay.AssertConsumed() == nil {
		t.Fatalf("request drift was accepted: status=%d", response.StatusCode)
	}
}

func TestModelTapeReplayMapsRequestLocalRuntimeValuesWithoutIgnoringBusinessFacts(t *testing.T) {
	type volatileValues struct {
		contextRevision, envelopeVersion string
		recordID, recordVersion          string
		source, scope, proof, citationID string
		resultReferenceSHA               string
		summaryReferenceSHA              string
	}
	recorded := volatileValues{
		contextRevision: strings.Repeat("1", 64), envelopeVersion: strings.Repeat("2", 64),
		recordID: "rec_11111111111111111111111111111111", recordVersion: "2026-12-01T08:37:20.27Z",
		source: "runtime-business-v2:" + strings.Repeat("3", 64), scope: strings.Repeat("4", 64),
		proof: "2:" + strings.Repeat("5", 64) + ":" + strings.Repeat("6", 64), citationID: "business_77777777777777777777777777777777",
		resultReferenceSHA:  strings.Repeat("7", 64),
		summaryReferenceSHA: strings.Repeat("6", 64),
	}
	replayed := volatileValues{
		contextRevision: strings.Repeat("8", 64), envelopeVersion: strings.Repeat("9", 64),
		recordID: "rec_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", recordVersion: "2026-12-01T09:11:12.345Z",
		source: "runtime-business-v2:" + strings.Repeat("b", 64), scope: strings.Repeat("c", 64),
		proof: "2:" + strings.Repeat("d", 64) + ":" + strings.Repeat("e", 64), citationID: "business_ffffffffffffffffffffffffffffffff",
		resultReferenceSHA:  strings.Repeat("f", 64),
		summaryReferenceSHA: strings.Repeat("e", 64),
	}
	const businessChecksum = "abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd"
	const businessSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	body := func(values volatileValues, checksum string) []byte {
		embedded := fmt.Sprintf(`{"content":{"context_revision":%q},"version":%q}`, values.contextRevision, values.envelopeVersion)
		toolResult := fmt.Sprintf(`{"source":%q,"scope_sha256":%q,"data":{"items":[{"id":%q,"version":%q,"data":{"checksum":%q,"sha256":%q,"payload_sha256":%q}}]},"host_proof":%q,"citations":[{"id":%q,"record_id":%q}],"reference":{"conversation_id":"conv_11111111111111111111111111111111","run_id":"crun_11111111111111111111111111111111","step":0,"call_id":"call-1","sha256":%q},"summary_references":[{"kind":"tool_result","payload_bytes":128,"payload_sha256":%q}]}`, values.source, values.scope, values.recordID, values.recordVersion, checksum, businessSHA256, businessSHA256, values.proof, values.citationID, values.recordID, values.resultReferenceSHA, values.summaryReferenceSHA)
		encoded, err := json.Marshal(map[string]any{
			"model": "fixture-model", "reasoning": map[string]any{"effort": "high"}, "max_output_tokens": 2048,
			"input": []any{map[string]any{"role": "system", "content": "Current host data:\n" + embedded}, map[string]any{
				"role": "tool", "content": toolResult,
				"result_reference": map[string]any{"conversation_id": "conv_11111111111111111111111111111111", "run_id": "crun_11111111111111111111111111111111", "step": 0, "call_id": "call-1", "sha256": values.resultReferenceSHA},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	responseBody := func(values volatileValues) []byte {
		encoded, err := json.Marshal(map[string]any{"record_id": values.recordID, "version": values.recordVersion, "source": values.source, "scope_sha256": values.scope, "host_proof": values.proof, "citation_id": values.citationID, "result_reference_sha256": values.resultReferenceSHA, "summary_reference_sha256": values.summaryReferenceSHA})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write(responseBody(recorded))
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("a", 64), MethodSHA256: strings.Repeat("8", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "fixture-model", Fingerprint: "fixture-volatile", Reasoning: "high", Protocol: "responses", OutputTokens: 4_096}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	item, agent := CaseSpec{ID: "case-volatile"}, AgentSpec{ID: "candidate"}
	recorder, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, item, agent, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	request := func(controller *modelTapeController, payload []byte) (*http.Response, []byte) {
		req, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/responses", bytes.NewReader(payload))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Authorization", "Bearer "+controller.Credential())
		req.Header.Set("Idempotency-Key", "volatile-operation")
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		responseRaw, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		return response, responseRaw
	}
	response, _ := request(recorder, body(recorded, businessChecksum))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("record status=%d", response.StatusCode)
	}
	recorder.Close()
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	if _, _, _, err = recorder.Write(tapePath, modelTapeTestTiming(10_000)); err != nil {
		t.Fatal(err)
	}
	rawTape, err := os.ReadFile(tapePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{recorded.contextRevision, recorded.envelopeVersion, recorded.recordID, recorded.recordVersion, recorded.source, recorded.scope, recorded.proof, recorded.citationID, recorded.resultReferenceSHA, recorded.summaryReferenceSHA} {
		if bytes.Contains(rawTape, []byte(forbidden)) {
			t.Fatalf("tape retained run-local value %q", forbidden)
		}
	}
	normalizedRequest, _, err := normalizeModelTapeRequest(body(recorded, businessChecksum))
	if err != nil || !bytes.Contains(normalizedRequest, []byte(businessChecksum)) || !bytes.Contains(normalizedRequest, []byte(businessSHA256)) {
		t.Fatalf("request normalization removed an ordinary business hash: %v", err)
	}

	replay, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	response, replayBody := request(replay, body(replayed, businessChecksum))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("replay status=%d body=%s err=%v", response.StatusCode, replayBody, replay.AssertConsumed())
	}
	for _, required := range []string{replayed.recordID, replayed.recordVersion, replayed.source, replayed.scope, replayed.proof, replayed.citationID, replayed.resultReferenceSHA, replayed.summaryReferenceSHA} {
		if !bytes.Contains(replayBody, []byte(required)) {
			t.Fatalf("replayed response did not bind fresh run-local value %q: %s", required, replayBody)
		}
	}
	for _, forbidden := range []string{recorded.recordID, recorded.recordVersion, recorded.source, recorded.scope, recorded.proof, recorded.citationID, recorded.resultReferenceSHA, recorded.summaryReferenceSHA, modelTapeVolatileMarkerPrefix} {
		if bytes.Contains(replayBody, []byte(forbidden)) {
			t.Fatalf("replayed response retained recorded or reserved value %q: %s", forbidden, replayBody)
		}
	}
	if err = replay.AssertConsumed(); err != nil {
		t.Fatal(err)
	}
	replay.Close()

	drift, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer drift.Close()
	response, _ = request(drift, body(replayed, strings.Repeat("0", 64)))
	if response.StatusCode != http.StatusConflict || drift.AssertConsumed() == nil {
		t.Fatalf("ordinary business checksum drift was accepted: status=%d", response.StatusCode)
	}
}

func TestModelTapeReplayMapsRuntimeValuesSplitAcrossChatCompletionSSEFrames(t *testing.T) {
	recordedID := "rec_11111111111111111111111111111111"
	replayedID := "rec_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const businessChecksum = "abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd"
	requestBody := func(recordID, checksum string) []byte {
		encoded, err := json.Marshal(map[string]any{
			"model": "fixture-model", "max_tokens": 2048,
			"messages": []any{map[string]any{"role": "tool", "content": fmt.Sprintf(`{"record_id":%q,"checksum":%q}`, recordID, checksum)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		fragments := []string{`{"record_id":"`, recordedID[:4], recordedID[4:17], recordedID[17:], `"}`}
		for index, fragment := range fragments {
			toolCall := map[string]any{"index": 0, "function": map[string]any{"arguments": fragment}}
			if index == 0 {
				toolCall["id"] = "call-1"
				toolCall["type"] = "function"
				toolCall["function"].(map[string]any)["name"] = "get_record"
			}
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{toolCall}}}}})
			_, _ = fmt.Fprintf(writer, "data: %s\n\n", chunk)
		}
		usage, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 2}})
		_, _ = fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", usage)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("a", 64), MethodSHA256: strings.Repeat("9", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "fixture-model", Fingerprint: "fixture-sse", Protocol: "chat_completions", OutputTokens: 4_096}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	item, agent := CaseSpec{ID: "case-sse-volatile"}, AgentSpec{ID: "candidate"}
	recorder, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, item, agent, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	request := func(controller *modelTapeController, payload []byte) (*http.Response, []byte) {
		req, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/chat/completions", bytes.NewReader(payload))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Authorization", "Bearer "+controller.Credential())
		req.Header.Set("Idempotency-Key", "sse-volatile-operation")
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		responseRaw, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		return response, responseRaw
	}
	response, _ := request(recorder, requestBody(recordedID, businessChecksum))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("record status=%d", response.StatusCode)
	}
	recorder.Close()
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	if _, _, _, err = recorder.Write(tapePath, modelTapeTestTiming(10_000)); err != nil {
		t.Fatal(err)
	}
	var tape modelTape
	if err = decodeStrictJSONFile(tapePath, &tape); err != nil {
		t.Fatal(err)
	}
	if len(tape.Exchanges) != 1 || !bytes.Contains(tape.Exchanges[0].ResponseBody, []byte(modelTapeVolatileMarkerPrefix+"REC_1}")) || bytes.Contains(tape.Exchanges[0].ResponseBody, []byte(recordedID)) {
		t.Fatalf("fragmented runtime ID was not normalized in the tape")
	}

	replay, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	response, replayBody := request(replay, requestBody(replayedID, businessChecksum))
	if response.StatusCode != http.StatusOK || !bytes.Contains(replayBody, []byte(replayedID)) || bytes.Contains(replayBody, []byte(recordedID)) {
		t.Fatalf("replayed SSE did not bind the fresh runtime ID: status=%d body=%s", response.StatusCode, replayBody)
	}
	if err = replay.AssertConsumed(); err != nil {
		t.Fatal(err)
	}
	replay.Close()

	drift, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer drift.Close()
	response, _ = request(drift, requestBody(replayedID, strings.Repeat("0", 64)))
	if response.StatusCode != http.StatusConflict || drift.AssertConsumed() == nil {
		t.Fatalf("ordinary business checksum drift was accepted: status=%d", response.StatusCode)
	}
}

func TestModelTapeReplayMapsCollaborationRuntimeIDs(t *testing.T) {
	type runtimeIDs struct {
		manager      string
		worker       string
		conversation string
		run          string
		delegation   string
		interaction  string
	}
	recorded := runtimeIDs{
		manager:      "agent_11111111111111111111111111111111",
		worker:       "agent_22222222222222222222222222222222",
		conversation: "conv_33333333333333333333333333333333",
		run:          "crun_44444444444444444444444444444444",
		delegation:   "delegation_55555555555555555555555555555555",
		interaction:  "cint_66666666666666666666666666666666",
	}
	replayed := runtimeIDs{
		manager:      "agent_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		worker:       "agent_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		conversation: "conv_cccccccccccccccccccccccccccccccc",
		run:          "crun_dddddddddddddddddddddddddddddddd",
		delegation:   "delegation_eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		interaction:  "cint_ffffffffffffffffffffffffffffffff",
	}
	const businessID = "ticket_77777777777777777777777777777777"
	requestBody := func(ids runtimeIDs) []byte {
		encoded, err := json.Marshal(map[string]any{
			"model": "fixture-model", "reasoning": map[string]any{"effort": "high"}, "max_output_tokens": 2048,
			"input": []any{map[string]any{
				"role": "tool",
				"content": fmt.Sprintf(
					`{"manager_id":%q,"worker_id":%q,"conversation_id":%q,"run_id":%q,"delegation_id":%q,"interaction_id":%q,"business_id":%q}`,
					ids.manager, ids.worker, ids.conversation, ids.run, ids.delegation, ids.interaction, businessID,
				),
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	responseBody := func(ids runtimeIDs) []byte {
		encoded, err := json.Marshal(map[string]any{
			"manager_id": ids.manager, "worker_id": ids.worker,
			"conversation_id": ids.conversation, "run_id": ids.run,
			"delegation_id": ids.delegation, "interaction_id": ids.interaction,
			"business_id": businessID,
		})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write(responseBody(recorded))
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("a", 64), MethodSHA256: strings.Repeat("b", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "fixture-model", Fingerprint: "fixture-collaboration-ids", Reasoning: "high", Protocol: "responses", OutputTokens: 4_096}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	item, agent := CaseSpec{ID: "case-collaboration-ids"}, AgentSpec{ID: "candidate"}
	recorder, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, item, agent, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	request := func(controller *modelTapeController, payload []byte) (*http.Response, []byte) {
		req, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/responses", bytes.NewReader(payload))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Authorization", "Bearer "+controller.Credential())
		req.Header.Set("Idempotency-Key", "collaboration-runtime-ids")
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		raw, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		return response, raw
	}
	response, _ := request(recorder, requestBody(recorded))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("record status=%d", response.StatusCode)
	}
	recorder.Close()
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	if _, _, _, err = recorder.Write(tapePath, modelTapeTestTiming(10_000)); err != nil {
		t.Fatal(err)
	}
	var tape modelTape
	if err = decodeStrictJSONFile(tapePath, &tape); err != nil {
		t.Fatal(err)
	}
	if len(tape.Exchanges) != 1 {
		t.Fatalf("recorded %d exchanges, want 1", len(tape.Exchanges))
	}
	recordedResponse := tape.Exchanges[0].ResponseBody
	for _, forbidden := range []string{recorded.manager, recorded.worker, recorded.conversation, recorded.run, recorded.delegation, recorded.interaction} {
		if bytes.Contains(recordedResponse, []byte(forbidden)) {
			t.Fatalf("tape retained run-local collaboration ID %q", forbidden)
		}
	}
	if !bytes.Contains(recordedResponse, []byte(businessID)) {
		t.Fatal("tape removed an ordinary business identifier")
	}

	replay, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	response, replayBody := request(replay, requestBody(replayed))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("replay status=%d body=%s err=%v", response.StatusCode, replayBody, replay.AssertConsumed())
	}
	for _, required := range []string{replayed.manager, replayed.worker, replayed.conversation, replayed.run, replayed.delegation, replayed.interaction, businessID} {
		if !bytes.Contains(replayBody, []byte(required)) {
			t.Fatalf("replayed response did not bind value %q: %s", required, replayBody)
		}
	}
	for _, forbidden := range []string{recorded.manager, recorded.worker, recorded.conversation, recorded.run, recorded.delegation, recorded.interaction, modelTapeVolatileMarkerPrefix} {
		if bytes.Contains(replayBody, []byte(forbidden)) {
			t.Fatalf("replayed response retained recorded or reserved value %q: %s", forbidden, replayBody)
		}
	}
	if err = replay.AssertConsumed(); err != nil {
		t.Fatal(err)
	}
	replay.Close()
}

func TestModelTapeNormalizesOnlyAgentListRuntimeMetadata(t *testing.T) {
	type runtimeMetadata struct {
		manager, worker, user string
		checkedAt, createdAt  string
		fingerprint           string
	}
	recorded := runtimeMetadata{
		manager: "agent_11111111111111111111111111111111", worker: "agent_22222222222222222222222222222222", user: "user_33333333333333333333333333333333",
		checkedAt: "2026-12-01T15:54:17.328662Z", createdAt: "2026-12-01T15:54:13.711Z", fingerprint: strings.Repeat("4", 64),
	}
	replayed := runtimeMetadata{
		manager: "agent_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", worker: "agent_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", user: "user_cccccccccccccccccccccccccccccccc",
		checkedAt: "2026-12-01T16:00:37.557228Z", createdAt: "2026-12-01T16:00:35.942Z", fingerprint: strings.Repeat("d", 64),
	}
	const businessTimestamp = "2026-10-05T08:00:00Z"
	const businessFingerprint = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	requestBody := func(metadata runtimeMetadata, businessTime, businessHash string, businessItems []string) []byte {
		items := []any{
			map[string]any{"owner_user_id": metadata.user, "id": metadata.manager, "name": "Manager", "created_at": metadata.createdAt, "updated_at": metadata.createdAt},
			map[string]any{"owner_user_id": metadata.user, "id": metadata.worker, "name": "Worker", "created_at": metadata.createdAt, "updated_at": metadata.createdAt},
		}
		if metadata.manager != recorded.manager {
			items[0], items[1] = items[1], items[0]
		}
		toolResult, err := json.Marshal(map[string]any{
			"status": "completed",
			"content": map[string]any{
				"availability": []any{
					map[string]any{"agent_id": metadata.worker, "state": "ready", "checked_at": metadata.checkedAt},
					map[string]any{"agent_id": metadata.manager, "state": "blocked", "checked_at": metadata.checkedAt},
				},
				"items":         items,
				"model_catalog": []any{map[string]any{"key": "default", "identity": map[string]any{"provider": "gateway", "protocol": "chat_completions", "model": "fixture-model", "fingerprint": metadata.fingerprint}}},
				"complete":      true, "recommended_agent_id": metadata.worker, "basis": "fixture", "history_complete": true,
			},
			"reference": map[string]any{"conversation_id": "conv_55555555555555555555555555555555", "run_id": "crun_66666666666666666666666666666666", "step": 0, "call_id": "call-1", "sha256": strings.Repeat("7", 64)},
		})
		if err != nil {
			t.Fatal(err)
		}
		request, err := json.Marshal(map[string]any{
			"model": "fixture-model",
			"messages": []any{
				map[string]any{"role": "system", "content": "Agent " + metadata.manager},
				map[string]any{"role": "tool", "content": string(toolResult)},
			},
			"business_checked_at":  businessTime,
			"business_fingerprint": businessHash,
			"business_items":       businessItems,
		})
		if err != nil {
			t.Fatal(err)
		}
		return request
	}
	normalizedRecorded, _, err := normalizeModelTapeRequest(requestBody(recorded, businessTimestamp, businessFingerprint, []string{"alpha", "beta"}))
	if err != nil {
		t.Fatal(err)
	}
	normalizedReplayed, _, err := normalizeModelTapeRequest(requestBody(replayed, businessTimestamp, businessFingerprint, []string{"alpha", "beta"}))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(normalizedRecorded, normalizedReplayed) {
		t.Fatal("agent_list runtime metadata did not normalize deterministically")
	}
	for _, required := range []string{businessTimestamp, businessFingerprint, modelTapeVolatileMarkerPrefix + "AGENT_CHECKED_AT_1}", modelTapeVolatileMarkerPrefix + "AGENT_MODEL_FINGERPRINT_1}"} {
		if !bytes.Contains(normalizedRecorded, []byte(required)) {
			t.Fatalf("normalized request did not retain expected value %q", required)
		}
	}
	drifted, _, err := normalizeModelTapeRequest(requestBody(replayed, "2026-10-06T08:00:00Z", strings.Repeat("e", 64), []string{"alpha", "beta"}))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(normalizedRecorded, drifted) {
		t.Fatal("ordinary business timestamp and fingerprint drift was accepted")
	}
	driftedOrder, _, err := normalizeModelTapeRequest(requestBody(replayed, businessTimestamp, businessFingerprint, []string{"beta", "alpha"}))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(normalizedRecorded, driftedOrder) {
		t.Fatal("ordinary business array order drift was accepted")
	}
}

func TestModelTapeNormalizesOnlyDelegationRuntimeMetadata(t *testing.T) {
	type runtimeMetadata struct {
		manager, worker, user, workspace, conversation, run, child, delegation, task, runtime string
		createdAt, startedAt, fingerprint                                                     string
	}
	recorded := runtimeMetadata{
		manager: "agent_11111111111111111111111111111111", worker: "agent_22222222222222222222222222222222", user: "user_33333333333333333333333333333333", workspace: "ws_44444444444444444444444444444444",
		conversation: "conv_55555555555555555555555555555555", run: "crun_66666666666666666666666666666666", child: "conv_77777777777777777777777777777777", delegation: "delegation_88888888888888888888888888888888", task: "task_99999999999999999999999999999999", runtime: "runtime-record-12345",
		createdAt: "2026-12-01T16:58:48.049Z", startedAt: "2026-12-01T16:58:48.049Z", fingerprint: strings.Repeat("4", 64),
	}
	replayed := runtimeMetadata{
		manager: "agent_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", worker: "agent_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", user: "user_cccccccccccccccccccccccccccccccc", workspace: "ws_dddddddddddddddddddddddddddddddd",
		conversation: "conv_eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", run: "crun_ffffffffffffffffffffffffffffffff", child: "conv_0123456789abcdef0123456789abcdef", delegation: "delegation_123456789abcdef0123456789abcdef0", task: "task_23456789abcdef0123456789abcdef01", runtime: "runtime-replay-23456",
		createdAt: "2026-12-01T17:01:57.454Z", startedAt: "2026-12-01T17:01:57.453Z", fingerprint: strings.Repeat("d", 64),
	}
	const businessTimestamp = "2026-10-05T08:00:00Z"
	const businessFingerprint = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	requestBody := func(metadata runtimeMetadata, businessTime, businessHash string, includeCompletion bool) []byte {
		result := map[string]any{
			"status": "completed", "resource_id": metadata.delegation,
			"content": map[string]any{
				"id": metadata.delegation, "status": "accepted", "task_id": metadata.task,
				"source_conversation_id": metadata.conversation, "source_run_id": metadata.run, "conversation_id": metadata.child,
				"from_agent_id": metadata.manager, "to_agent_id": metadata.worker, "owner_user_id": metadata.user,
				"created_at": metadata.createdAt, "updated_at": metadata.createdAt,
				"assignments": []any{map[string]any{"task_id": metadata.task, "conversation_id": metadata.child, "created_at": metadata.createdAt, "execution_subject": map[string]any{"runtime_id": metadata.runtime, "user_id": metadata.user, "workspace_id": metadata.workspace}}},
				"task":        map[string]any{"id": metadata.task, "goal_progress": map[string]any{"updated_at": metadata.createdAt}},
				"work_usage":  map[string]any{"started_at": metadata.startedAt},
				"model":       map[string]any{"identity": map[string]any{"provider": "gateway", "protocol": "chat_completions", "model": "fixture-model", "fingerprint": metadata.fingerprint}},
			},
			"reference": map[string]any{"conversation_id": metadata.conversation, "run_id": metadata.run, "sha256": strings.Repeat(map[bool]string{true: "7", false: "8"}[metadata.manager == recorded.manager], 64)},
		}
		if includeCompletion {
			result["completion"] = "accepted"
		}
		toolResult, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		request, err := json.Marshal(map[string]any{
			"model": "fixture-model", "messages": []any{map[string]any{"role": "tool", "content": string(toolResult)}},
			"business_updated_at": businessTime, "business_fingerprint": businessHash,
		})
		if err != nil {
			t.Fatal(err)
		}
		return request
	}
	normalizedRecorded, _, err := normalizeModelTapeRequest(requestBody(recorded, businessTimestamp, businessFingerprint, true))
	if err != nil {
		t.Fatal(err)
	}
	normalizedReplayed, _, err := normalizeModelTapeRequest(requestBody(replayed, businessTimestamp, businessFingerprint, true))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(normalizedRecorded, normalizedReplayed) {
		t.Fatal("delegation runtime metadata did not normalize deterministically")
	}
	for _, required := range []string{businessTimestamp, businessFingerprint, modelTapeVolatileMarkerPrefix + "TASK_1}", modelTapeVolatileMarkerPrefix + "DELEGATION_MODEL_FINGERPRINT_1}"} {
		if !bytes.Contains(normalizedRecorded, []byte(required)) {
			t.Fatalf("normalized request did not retain expected value %q", required)
		}
	}
	readRecorded, _, err := normalizeModelTapeRequest(requestBody(recorded, businessTimestamp, businessFingerprint, false))
	if err != nil {
		t.Fatal(err)
	}
	readReplayed, _, err := normalizeModelTapeRequest(requestBody(replayed, businessTimestamp, businessFingerprint, false))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readRecorded, readReplayed) {
		t.Fatal("delegation_get runtime metadata did not normalize deterministically")
	}
	drifted, _, err := normalizeModelTapeRequest(requestBody(replayed, "2026-10-06T08:00:00Z", strings.Repeat("e", 64), true))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(normalizedRecorded, drifted) {
		t.Fatal("ordinary business timestamp and fingerprint drift was accepted")
	}
}

func TestModelTapeNormalizesSummaryReferencesInEitherFieldOrder(t *testing.T) {
	requestBody := func(forward, reverse, compact, business string) []byte {
		encoded, err := json.Marshal(map[string]any{
			"model": "fixture-model",
			"messages": []any{map[string]any{
				"role": "system",
				"content": fmt.Sprintf(
					"forward payload_bytes=128; payload_sha256=%s\nreverse payload_sha256=%s; payload_bytes=64\ncompact payload_bytes=32;sha256=%s\nbusiness sha256=%s",
					forward, reverse, compact, business,
				),
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	const businessSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	recorded := requestBody(strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64), businessSHA)
	replayed := requestBody(strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), businessSHA)
	normalizedRecorded, _, err := normalizeModelTapeRequest(recorded)
	if err != nil {
		t.Fatal(err)
	}
	normalizedReplayed, _, err := normalizeModelTapeRequest(replayed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(normalizedRecorded, normalizedReplayed) {
		t.Fatal("summary reference field ordering changed the normalized request")
	}
	if !bytes.Contains(normalizedRecorded, []byte(businessSHA)) || !bytes.Contains(normalizedRecorded, []byte(modelTapeVolatileMarkerPrefix+"SUMMARY_REFERENCE_1}")) || !bytes.Contains(normalizedRecorded, []byte(modelTapeVolatileMarkerPrefix+"SUMMARY_REFERENCE_2}")) || !bytes.Contains(normalizedRecorded, []byte(modelTapeVolatileMarkerPrefix+"SUMMARY_REFERENCE_3}")) {
		t.Fatal("summary reference normalization removed a business hash or missed a proven reference")
	}
}

func TestModelTapeNormalizesConversationSummaryRuntimeID(t *testing.T) {
	requestBody := func(summaryID, businessSHA string) []byte {
		encoded, err := json.Marshal(map[string]any{
			"model": "fixture-model",
			"messages": []any{map[string]any{
				"role":    "system",
				"content": fmt.Sprintf("Stored history locator: summary_id=%s; business_checksum=%s", summaryID, businessSHA),
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	const businessSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	recorded := requestBody("summary_1111111111111111111111111111111111111111", businessSHA)
	replayed := requestBody("summary_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", businessSHA)
	normalizedRecorded, _, err := normalizeModelTapeRequest(recorded)
	if err != nil {
		t.Fatal(err)
	}
	normalizedReplayed, _, err := normalizeModelTapeRequest(replayed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(normalizedRecorded, normalizedReplayed) || !bytes.Contains(normalizedRecorded, []byte(modelTapeVolatileMarkerPrefix+"SUMMARY_1}")) {
		t.Fatalf("conversation summary Runtime identity was not normalized\nrecord=%s\nreplay=%s", normalizedRecorded, normalizedReplayed)
	}
	if !bytes.Contains(normalizedRecorded, []byte(businessSHA)) {
		t.Fatal("conversation summary normalization removed an ordinary business checksum")
	}
}

func TestModelTapeNormalizesOnlyRuntimeTaskRowTimestamps(t *testing.T) {
	requestBody := func(workspaceID, recordID, createdAt, businessReviewedAt string) []byte {
		toolResult, err := json.Marshal(map[string]any{
			"items": []any{map[string]any{
				"id": 1, "workspace_id": workspaceID, "record_id": recordID,
				"data":       map[string]any{"reference": "VND-318", "reviewed_at": businessReviewedAt},
				"created_at": createdAt, "updated_at": createdAt,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		request, err := json.Marshal(map[string]any{
			"model": "fixture-model", "max_tokens": 2048,
			"messages": []any{map[string]any{"role": "tool", "content": string(toolResult)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return request
	}
	recorded := requestBody("ws_11111111111111111111111111111111", "rec_22222222222222222222222222222222", "2026-12-01T11:40:05.377Z", "2026-10-05T08:00:00Z")
	replayed := requestBody("ws_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "rec_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "2026-12-01T12:02:36.037Z", "2026-10-05T08:00:00Z")
	normalizedRecorded, _, err := normalizeModelTapeRequest(recorded)
	if err != nil {
		t.Fatal(err)
	}
	normalizedReplayed, _, err := normalizeModelTapeRequest(replayed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(normalizedRecorded, normalizedReplayed) || !bytes.Contains(normalizedRecorded, []byte(modelTapeVolatileMarkerPrefix+"RECORD_CREATED_AT_1}")) {
		t.Fatalf("Runtime task row timestamps were not normalized\nrecord=%s\nreplay=%s", normalizedRecorded, normalizedReplayed)
	}
	driftedBusinessTime := requestBody("ws_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "rec_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "2026-12-01T12:02:36.037Z", "2026-10-06T08:00:00Z")
	normalizedDrift, _, err := normalizeModelTapeRequest(driftedBusinessTime)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(normalizedRecorded, normalizedDrift) {
		t.Fatal("ordinary business timestamp drift was accepted")
	}
	withoutRuntimeEnvelope := requestBody("workspace-business-key", "VND-318", "2026-12-01T11:40:05.377Z", "2026-10-05T08:00:00Z")
	normalizedOrdinary, _, err := normalizeModelTapeRequest(withoutRuntimeEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(normalizedOrdinary, []byte("2026-12-01T11:40:05.377Z")) {
		t.Fatal("timestamp outside a Runtime row envelope was normalized")
	}
}

func TestModelTapeReplayMapsRuntimeValuesInsideGzipResponses(t *testing.T) {
	recordedID := "business_11111111111111111111111111111111"
	replayedID := "business_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	requestBody := func(citationID string) []byte {
		encoded, err := json.Marshal(map[string]any{
			"model": "fixture-model", "max_tokens": 2048,
			"messages": []any{map[string]any{"role": "system", "content": "citation=" + citationID}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Content-Encoding", "gzip")
		compressed := gzip.NewWriter(writer)
		_, _ = fmt.Fprintf(compressed, `{"choices":[{"message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`, "citation="+recordedID)
		if err := compressed.Close(); err != nil {
			t.Errorf("close gzip response: %v", err)
		}
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("a", 64), MethodSHA256: strings.Repeat("7", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "fixture-model", Fingerprint: "fixture-gzip", Protocol: "chat_completions", OutputTokens: 4_096}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	item, agent := CaseSpec{ID: "case-gzip-volatile"}, AgentSpec{ID: "candidate"}
	recorder, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, item, agent, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	request := func(controller *modelTapeController, payload []byte) (*http.Response, []byte) {
		req, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/chat/completions", bytes.NewReader(payload))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Authorization", "Bearer "+controller.Credential())
		req.Header.Set("Idempotency-Key", "gzip-volatile-operation")
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		responseRaw, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		return response, responseRaw
	}
	response, liveBody := request(recorder, requestBody(recordedID))
	if response.StatusCode != http.StatusOK || !bytes.Contains(liveBody, []byte(recordedID)) {
		t.Fatalf("record gzip response: status=%d body=%s", response.StatusCode, liveBody)
	}
	recorder.Close()
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	if _, _, _, err = recorder.Write(tapePath, modelTapeTestTiming(10_000)); err != nil {
		t.Fatal(err)
	}
	var tape modelTape
	if err = decodeStrictJSONFile(tapePath, &tape); err != nil {
		t.Fatal(err)
	}
	if len(tape.Exchanges) != 1 || !bytes.Contains(tape.Exchanges[0].ResponseBody, []byte(modelTapeVolatileMarkerPrefix+"BUSINESS_1}")) || bytes.Contains(tape.Exchanges[0].ResponseBody, []byte(recordedID)) {
		t.Fatalf("gzip response was not decoded and normalized in the tape")
	}
	for name := range tape.Exchanges[0].ResponseHeaders {
		if strings.EqualFold(name, "Content-Encoding") {
			t.Fatalf("decoded tape retained Content-Encoding: %+v", tape.Exchanges[0].ResponseHeaders)
		}
	}

	replay, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	response, replayBody := request(replay, requestBody(replayedID))
	if response.StatusCode != http.StatusOK || !bytes.Contains(replayBody, []byte(replayedID)) || bytes.Contains(replayBody, []byte(recordedID)) {
		t.Fatalf("replayed gzip response did not bind the fresh runtime ID: status=%d body=%s", response.StatusCode, replayBody)
	}
	if err = replay.AssertConsumed(); err != nil {
		t.Fatal(err)
	}
}

func TestModelTapeReplayRejectsOperationKindDrift(t *testing.T) {
	suite := Suite{DatasetSHA256: strings.Repeat("b", 64), MethodSHA256: strings.Repeat("3", 64), Model: ModelSpec{BaseURL: "https://models.example.test/v1", Model: "fixture-model", Fingerprint: "fixture-2", Reasoning: "high", Protocol: "responses", OutputTokens: 4_096}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	item, agent := CaseSpec{ID: "case-operation-kind"}, AgentSpec{ID: "candidate"}
	suiteSHA256, _ := SuiteSHA256(suite)
	requestBody := []byte(`{"model":"fixture-model","reasoning":{"effort":"high"},"max_output_tokens":2048}`)
	tape := modelTape{
		Schema: modelTapeSchema, Version: modelTapeVersion, DatasetSHA256: suite.DatasetSHA256, MethodSHA256: suite.MethodSHA256, SuiteSHA256: suiteSHA256, CaseID: item.ID, AgentID: agent.ID, Repetition: 1, Model: suite.Model.Model, ModelFingerprint: suite.Model.Fingerprint, Reasoning: suite.Model.Reasoning, Protocol: suite.Model.Protocol, MaxModelCalls: suite.Budget.MaxModelCalls, MaxOutputTokens: suite.Model.OutputTokens,
		Exchanges: []modelTapeExchange{{Sequence: 1, ConcurrencyGroup: 1, Method: http.MethodPost, Path: "/v1/responses", RequestModel: suite.Model.Model, RequestReasoning: suite.Model.Reasoning, RequestMaxOutput: 2_048, RequestOperation: 1, RequestKind: modelOperationAuxiliary, RequestSHA256: digestBytes(requestBody), ResponseStatus: 200, ResponseBody: []byte(`{}`), ResponseSHA256: digestBytes([]byte(`{}`))}},
	}
	tape, _ = sealModelTape(tape)
	path := filepath.Join(t.TempDir(), "model.tape.json")
	raw, _ := json.Marshal(tape)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	replay, err := newReplayModelTapeController(path, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	request, err := http.NewRequest(http.MethodPost, replay.BaseURL()+"/responses", bytes.NewReader(requestBody))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "conversation:run-one:step:0")
	request.Header.Set("Authorization", "Bearer "+replay.Credential())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict || replay.AssertConsumed() == nil {
		t.Fatalf("operation-kind drift was accepted: status=%d", response.StatusCode)
	}
}

func TestModelRequestIdentityUsesProtocolSpecificReasoning(t *testing.T) {
	tests := []struct {
		protocol string
		body     string
	}{
		{protocol: "chat_completions", body: `{"model":"frozen","reasoning_effort":"high","max_completion_tokens":512}`},
		{protocol: "messages", body: `{"model":"frozen","output_config":{"effort":"high"},"max_tokens":512}`},
		{protocol: "responses", body: `{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`},
	}
	for _, test := range tests {
		t.Run(test.protocol, func(t *testing.T) {
			identity, err := parseModelRequestIdentity([]byte(test.body), test.protocol)
			if err != nil || identity.Model != "frozen" || identity.Reasoning != "high" || identity.MaxOutputTokens != 512 {
				t.Fatalf("identity=%+v err=%v", identity, err)
			}
		})
	}
	if _, err := parseModelRequestIdentity([]byte(`{"model":"frozen","model":"other","reasoning":{"effort":"high"},"max_output_tokens":512}`), "responses"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate model field was accepted: %v", err)
	}
	if _, err := parseModelRequestIdentity([]byte(`{"model":"frozen","reasoning":{"effort":"high","effort":"low"},"max_output_tokens":512}`), "responses"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate reasoning field was accepted: %v", err)
	}
}

func TestModelTapeRejectsRequestsOutsideFrozenModelContract(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		upstreamCalls.Add(1)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("c", 64), MethodSHA256: strings.Repeat("4", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "frozen", Fingerprint: "fixture-3", Reasoning: "high", Protocol: "responses", OutputTokens: 1_024}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	item, agent := CaseSpec{ID: "case-3"}, AgentSpec{ID: "candidate"}
	tests := []struct {
		name, method, path, body, want          string
		omitOperationKey, duplicateOperationKey bool
	}{
		{name: "model", method: http.MethodPost, path: "/responses", body: `{"model":"other","reasoning":{"effort":"high"},"max_output_tokens":512}`, want: "frozen model"},
		{name: "reasoning", method: http.MethodPost, path: "/responses", body: `{"model":"frozen","reasoning":{"effort":"low"},"max_output_tokens":512}`, want: "reasoning effort"},
		{name: "missing reasoning", method: http.MethodPost, path: "/responses", body: `{"model":"frozen","max_output_tokens":512}`, want: "reasoning effort"},
		{name: "missing output limit", method: http.MethodPost, path: "/responses", body: `{"model":"frozen","reasoning":{"effort":"high"}}`, want: "output token limit"},
		{name: "oversized output limit", method: http.MethodPost, path: "/responses", body: `{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":2048}`, want: "frozen output token"},
		{name: "endpoint", method: http.MethodPost, path: "/chat/completions", body: `{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`, want: "endpoint"},
		{name: "query", method: http.MethodPost, path: "/responses?route=other", body: `{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`, want: "endpoint"},
		{name: "method", method: http.MethodPut, path: "/responses", body: `{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`, want: "endpoint"},
		{name: "missing operation identity", method: http.MethodPost, path: "/responses", body: `{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`, want: "operation identity", omitOperationKey: true},
		{name: "ambiguous operation identity", method: http.MethodPost, path: "/responses", body: `{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`, want: "operation identity", duplicateOperationKey: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			controller, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, item, agent, 1, t.TempDir(), t.TempDir(), "credential")
			if err != nil {
				t.Fatal(err)
			}
			defer controller.Close()
			request, err := http.NewRequest(test.method, controller.BaseURL()+test.path, strings.NewReader(test.body))
			if err != nil {
				t.Fatal(err)
			}
			if !test.omitOperationKey {
				request.Header.Set("Idempotency-Key", "contract-operation")
			}
			request.Header.Set("Authorization", "Bearer "+controller.Credential())
			if test.duplicateOperationKey {
				request.Header.Add("Idempotency-Key", "other-operation")
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("status=%d", response.StatusCode)
			}
			if _, _, _, err = controller.Write(filepath.Join(t.TempDir(), "model.tape.json"), modelTapeTestTiming(10_000)); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("invalid request did not poison tape: %v", err)
			}
		})
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("invalid model requests reached upstream: %d", upstreamCalls.Load())
	}
}

func TestModelTapeBlocksRequestsBeyondFrozenModelCallLimit(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		_, _ = io.WriteString(writer, `{"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("d", 64), MethodSHA256: strings.Repeat("5", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "frozen", Fingerprint: "fixture-4", Reasoning: "high", Protocol: "responses", OutputTokens: 1_024}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	controller, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, CaseSpec{ID: "case-4"}, AgentSpec{ID: "candidate"}, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	request := func() *http.Response {
		req, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/responses", strings.NewReader(`{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "capped-operation")
		req.Header.Set("Authorization", "Bearer "+controller.Credential())
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		return response
	}
	first := request()
	_ = first.Body.Close()
	second := request()
	_ = second.Body.Close()
	if first.StatusCode != http.StatusOK || second.StatusCode != http.StatusTooManyRequests || upstreamCalls.Load() != 1 {
		t.Fatalf("model call cap was not enforced: first=%d second=%d upstream=%d", first.StatusCode, second.StatusCode, upstreamCalls.Load())
	}
	if _, _, _, err = controller.Write(filepath.Join(t.TempDir(), "model.tape.json"), modelTapeTestTiming(10_000)); err == nil || !strings.Contains(err.Error(), "model call limit") {
		t.Fatalf("model call overflow did not poison tape: %v", err)
	}
}

func TestModelTapeRejectsOperationIdentityReuseWithDifferentContent(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		_, _ = io.WriteString(writer, `{"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("8", 64), MethodSHA256: strings.Repeat("9", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "frozen", Fingerprint: "fixture-identity", Reasoning: "high", Protocol: "responses", OutputTokens: 1_024}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 2}}
	item, agent := CaseSpec{ID: "identity-reuse"}, AgentSpec{ID: "candidate"}
	controller, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, item, agent, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	request := func(value string) *http.Response {
		req, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/responses", strings.NewReader(`{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512,"value":"`+value+`"}`))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "stable-operation")
		req.Header.Set("Authorization", "Bearer "+controller.Credential())
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		return response
	}
	first := request("first")
	_ = first.Body.Close()
	second := request("changed")
	_ = second.Body.Close()
	if first.StatusCode != http.StatusOK || second.StatusCode != http.StatusConflict || upstreamCalls.Load() != 1 {
		t.Fatalf("changed operation content reached upstream: first=%d second=%d upstream=%d", first.StatusCode, second.StatusCode, upstreamCalls.Load())
	}
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	if _, exchanges, _, writeErr := controller.Write(tapePath, modelTapeTestTiming(10_000)); writeErr != nil || exchanges != 2 {
		t.Fatalf("changed operation identity rejection was not retained: exchanges=%d err=%v", exchanges, writeErr)
	}
	var tape modelTape
	if err = decodeStrictJSONFile(tapePath, &tape); err != nil || tape.Exchanges[1].RejectionCode != modelRejectionOperationConflict || tape.Exchanges[1].ResponseStatus != http.StatusConflict {
		t.Fatalf("changed operation identity rejection evidence is invalid: tape=%+v err=%v", tape, err)
	}
	usage, usageErr := controller.ObservedUsage()
	if usageErr != nil || usage.ModelCalls != 2 || usage.ModelOperations != 1 {
		t.Fatalf("changed operation identity usage=%+v err=%v", usage, usageErr)
	}
	replay, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	replayRequest := func(value string) *http.Response {
		req, requestErr := http.NewRequest(http.MethodPost, replay.BaseURL()+"/responses", strings.NewReader(`{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512,"value":"`+value+`"}`))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "stable-operation")
		req.Header.Set("Authorization", "Bearer "+replay.Credential())
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		return response
	}
	replayedFirst, replayedSecond := replayRequest("first"), replayRequest("changed")
	_ = replayedFirst.Body.Close()
	_ = replayedSecond.Body.Close()
	if replayedFirst.StatusCode != http.StatusOK || replayedSecond.StatusCode != http.StatusConflict {
		t.Fatalf("recorded operation rejection did not replay: first=%d second=%d", replayedFirst.StatusCode, replayedSecond.StatusCode)
	}
	if err = replay.AssertConsumed(); err != nil {
		t.Fatal(err)
	}
}

func TestModelTapeRejectsAmbiguousConcurrentOperations(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		close(started)
		<-release
		_, _ = io.WriteString(writer, `{"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("7", 64), MethodSHA256: strings.Repeat("8", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "frozen", Fingerprint: "fixture-concurrent-identity", Reasoning: "high", Protocol: "responses", OutputTokens: 1_024}, Budget: Budget{MaxSteps: 2, MaxModelCalls: 2}}
	controller, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, CaseSpec{ID: "concurrent-identity"}, AgentSpec{ID: "candidate"}, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	newRequest := func(key string) *http.Request {
		request, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/responses", strings.NewReader(`{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		request.Header.Set("Authorization", "Bearer "+controller.Credential())
		return request
	}
	type responseResult struct {
		response *http.Response
		err      error
	}
	firstRequest := newRequest("concurrent-operation-one")
	secondRequest := newRequest("concurrent-operation-two")
	firstResult := make(chan responseResult, 1)
	go func() {
		response, requestErr := http.DefaultClient.Do(firstRequest)
		firstResult <- responseResult{response: response, err: requestErr}
	}()
	<-started
	second, secondErr := http.DefaultClient.Do(secondRequest)
	if secondErr != nil {
		close(release)
		t.Fatal(secondErr)
	}
	_ = second.Body.Close()
	close(release)
	first := <-firstResult
	if first.err != nil {
		t.Fatal(first.err)
	}
	_ = first.response.Body.Close()
	if first.response.StatusCode != http.StatusOK || second.StatusCode != http.StatusConflict || upstreamCalls.Load() != 1 {
		t.Fatalf("ambiguous concurrent operations were accepted: first=%d second=%d upstream=%d", first.response.StatusCode, second.StatusCode, upstreamCalls.Load())
	}
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	if _, exchanges, _, writeErr := controller.Write(tapePath, modelTapeTestTiming(10_000)); writeErr != nil || exchanges != 2 {
		t.Fatalf("ambiguous concurrent rejection was not retained: exchanges=%d err=%v", exchanges, writeErr)
	}
	var tape modelTape
	if err = decodeStrictJSONFile(tapePath, &tape); err != nil || tape.Exchanges[1].RejectionCode != modelRejectionConcurrentIdentity || tape.Exchanges[1].ResponseStatus != http.StatusConflict {
		t.Fatalf("ambiguous concurrent rejection evidence is invalid: tape=%+v err=%v", tape, err)
	}
}

func TestModelTapeClassifiesExecutionStepsWithoutConflatingAuxiliaryOperations(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		_, _ = io.WriteString(writer, `{"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("0", 64), MethodSHA256: strings.Repeat("a", 64), Surface: SurfaceWeb, Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "frozen", Fingerprint: "fixture-operation-count", Reasoning: "high", Protocol: "responses", OutputTokens: 1_024}, Budget: Budget{MaxSteps: 4, MaxModelCalls: 7}}
	controller, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, CaseSpec{ID: "operation-count"}, AgentSpec{ID: "candidate"}, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	request := func(operationKey string) *http.Response {
		req, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/responses", strings.NewReader(`{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", operationKey)
		req.Header.Set("Authorization", "Bearer "+controller.Credential())
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		return response
	}
	taskAttempt := "agent-task-attempt:" + strings.Repeat("a", 64)
	operationKeys := []string{
		"memory-rank:" + strings.Repeat("b", 32),
		"conversation:run-one:step:0",
		"conversation:run-one:step:0",
		taskAttempt,
		taskAttempt + ":step:0",
		taskAttempt + ":format:1",
		taskAttempt + ":memory-candidates:0",
	}
	for _, operationKey := range operationKeys {
		response := request(operationKey)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("operation %q status=%d", operationKey, response.StatusCode)
		}
		_ = response.Body.Close()
	}
	if upstreamCalls.Load() != int32(len(operationKeys)) {
		t.Fatalf("upstream calls=%d want=%d", upstreamCalls.Load(), len(operationKeys))
	}
	usage, usageErr := controller.ObservedUsage()
	if usageErr != nil || usage.Steps != 4 || usage.ModelOperations != 6 || usage.ModelCalls != 7 {
		t.Fatalf("classified model operation usage=%+v err=%v", usage, usageErr)
	}
	if _, _, _, err = controller.Write(filepath.Join(t.TempDir(), "model.tape.json"), modelTapeTestTiming(10_000)); err != nil {
		t.Fatalf("valid independent model operations poisoned tape: %v", err)
	}
}

func TestModelOperationKindCoversAgentExecutionAndAuxiliaryNamespaces(t *testing.T) {
	taskAttempt := "agent-task-attempt:" + strings.Repeat("a", 64)
	tests := []struct {
		key        string
		kind       string
		classified bool
	}{
		{key: "conversation:run-one:step:0", kind: modelOperationExecutionStep, classified: true},
		{key: "conversation:run-one:" + strings.Repeat("b", 64), kind: modelOperationExecutionStep, classified: true},
		{key: taskAttempt, kind: modelOperationExecutionStep, classified: true},
		{key: taskAttempt + ":step:2", kind: modelOperationExecutionStep, classified: true},
		{key: taskAttempt + ":format:1", kind: modelOperationExecutionStep, classified: true},
		{key: "conversation:run-one:plan", kind: modelOperationAuxiliary, classified: true},
		{key: "summary:conversation-one:" + strings.Repeat("c", 64) + ":memory", kind: modelOperationAuxiliary, classified: true},
		{key: "memory-candidates:run-one", kind: modelOperationAuxiliary, classified: true},
		{key: "memory-rank:" + strings.Repeat("d", 32), kind: modelOperationAuxiliary, classified: true},
		{key: taskAttempt + ":memory-candidates:0", kind: modelOperationAuxiliary, classified: true},
		{key: "unknown-operation", kind: modelOperationAuxiliary, classified: false},
	}
	for _, test := range tests {
		kind, classified := modelOperationKind(test.key)
		if kind != test.kind || classified != test.classified {
			t.Errorf("operation %q kind=%q classified=%t", test.key, kind, classified)
		}
	}
}

func TestWebModelTapeRejectsUnclassifiedOperationKeys(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { upstreamCalls.Add(1) }))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("1", 64), MethodSHA256: strings.Repeat("2", 64), Surface: SurfaceWeb, Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "frozen", Fingerprint: "fixture-operation-contract", Reasoning: "high", Protocol: "responses", OutputTokens: 1_024}, Budget: Budget{MaxSteps: 1, MaxModelCalls: 1}}
	controller, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, CaseSpec{ID: "operation-contract"}, AgentSpec{ID: "candidate"}, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	request, err := http.NewRequest(http.MethodPost, controller.BaseURL()+"/responses", strings.NewReader(`{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "unknown-operation")
	request.Header.Set("Authorization", "Bearer "+controller.Credential())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusBadRequest || upstreamCalls.Load() != 0 || controller.AssertConsumed() == nil {
		t.Fatalf("unclassified Web operation was accepted: status=%d upstream=%d", response.StatusCode, upstreamCalls.Load())
	}
}

func TestModelTapeReplaysConcurrentRequestsIndependentOfArrivalOrder(t *testing.T) {
	startedA, startedB := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode concurrent request: %v", err)
			return
		}
		requestID, _ := payload["request"].(string)
		switch requestID {
		case "a":
			close(startedA)
			<-startedB
		case "b":
			close(startedB)
		default:
			t.Errorf("unexpected concurrent request %q", requestID)
		}
		_, _ = fmt.Fprintf(writer, `{"request":%q,"usage":{"input_tokens":1,"output_tokens":1}}`, requestID)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("e", 64), MethodSHA256: strings.Repeat("6", 64), Model: ModelSpec{BaseURL: upstream.URL + "/v1", Model: "frozen", Fingerprint: "fixture-5", Reasoning: "high", Protocol: "responses", OutputTokens: 1_024}, Budget: Budget{MaxSteps: 2, MaxModelCalls: 2}}
	item, agent := CaseSpec{ID: "case-5"}, AgentSpec{ID: "candidate"}
	recorder, err := newRecordingModelTapeController(upstream.URL+"/v1", suite, item, agent, 1, t.TempDir(), t.TempDir(), "credential")
	if err != nil {
		t.Fatal(err)
	}
	request := func(baseURL, proxyCredential, requestID string) (string, int, error) {
		req, requestErr := http.NewRequest(http.MethodPost, baseURL+"/responses", strings.NewReader(`{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512,"request":"`+requestID+`"}`))
		if requestErr != nil {
			return "", 0, requestErr
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "concurrent-operation-"+requestID)
		req.Header.Set("Authorization", "Bearer "+proxyCredential)
		response, requestErr := http.DefaultClient.Do(req)
		if requestErr != nil {
			return "", 0, requestErr
		}
		defer response.Body.Close()
		body, readErr := io.ReadAll(response.Body)
		return string(body), response.StatusCode, readErr
	}
	type result struct {
		body   string
		status int
		err    error
	}
	results := make(chan result, 2)
	go func() {
		body, status, requestErr := request(recorder.BaseURL(), recorder.Credential(), "a")
		results <- result{body: body, status: status, err: requestErr}
	}()
	<-startedA
	go func() {
		body, status, requestErr := request(recorder.BaseURL(), recorder.Credential(), "b")
		results <- result{body: body, status: status, err: requestErr}
	}()
	for range 2 {
		result := <-results
		if result.err != nil || result.status != http.StatusOK {
			t.Fatalf("record concurrent request: status=%d body=%s err=%v", result.status, result.body, result.err)
		}
	}
	recorder.Close()
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	if _, exchanges, _, err := recorder.Write(tapePath, modelTapeTestTiming(10_000)); err != nil || exchanges != 2 {
		t.Fatalf("write concurrent tape: exchanges=%d err=%v", exchanges, err)
	}
	var tape modelTape
	if err = decodeStrictJSONFile(tapePath, &tape); err != nil {
		t.Fatal(err)
	}
	if tape.Exchanges[0].ConcurrencyGroup != 1 || tape.Exchanges[1].ConcurrencyGroup != 1 {
		t.Fatalf("overlapping requests were not grouped: %+v", tape.Exchanges)
	}
	replay, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	for _, requestID := range []string{"b", "a"} {
		body, status, requestErr := request(replay.BaseURL(), replay.Credential(), requestID)
		if requestErr != nil || status != http.StatusOK || !strings.Contains(body, `"request":"`+requestID+`"`) {
			t.Fatalf("replay concurrent request %s: status=%d body=%s err=%v", requestID, status, body, requestErr)
		}
	}
	if err = replay.AssertConsumed(); err != nil {
		t.Fatal(err)
	}
}

func TestModelTapeReplayPreservesSequentialGroupOrder(t *testing.T) {
	suite := Suite{DatasetSHA256: strings.Repeat("f", 64), MethodSHA256: strings.Repeat("7", 64), Model: ModelSpec{BaseURL: "https://models.example.test/v1", Model: "frozen", Fingerprint: "fixture-6", Reasoning: "high", Protocol: "responses", OutputTokens: 1_024}, Budget: Budget{MaxSteps: 2, MaxModelCalls: 2}}
	item, agent := CaseSpec{ID: "case-6"}, AgentSpec{ID: "candidate"}
	suiteSHA256, _ := SuiteSHA256(suite)
	requestBody := func(requestID string) []byte {
		return []byte(`{"model":"frozen","reasoning":{"effort":"high"},"max_output_tokens":512,"request":"` + requestID + `"}`)
	}
	responseBody := []byte(`{"usage":{"input_tokens":1,"output_tokens":1}}`)
	tape := modelTape{
		Schema: modelTapeSchema, Version: modelTapeVersion, DatasetSHA256: suite.DatasetSHA256, MethodSHA256: suite.MethodSHA256, SuiteSHA256: suiteSHA256,
		CaseID: item.ID, AgentID: agent.ID, Repetition: 1, Model: suite.Model.Model, ModelFingerprint: suite.Model.Fingerprint, Reasoning: suite.Model.Reasoning, Protocol: suite.Model.Protocol, MaxModelCalls: suite.Budget.MaxModelCalls, MaxOutputTokens: suite.Model.OutputTokens,
		Exchanges: []modelTapeExchange{
			{Sequence: 1, ConcurrencyGroup: 1, Method: http.MethodPost, Path: "/v1/responses", RequestModel: suite.Model.Model, RequestReasoning: suite.Model.Reasoning, RequestMaxOutput: 512, RequestOperation: 1, RequestKind: modelOperationAuxiliary, RequestSHA256: digestBytes(requestBody("a")), ResponseStatus: 200, ResponseBody: responseBody, ResponseSHA256: digestBytes(responseBody)},
			{Sequence: 2, ConcurrencyGroup: 2, Method: http.MethodPost, Path: "/v1/responses", RequestModel: suite.Model.Model, RequestReasoning: suite.Model.Reasoning, RequestMaxOutput: 512, RequestOperation: 2, RequestKind: modelOperationAuxiliary, RequestSHA256: digestBytes(requestBody("b")), ResponseStatus: 200, ResponseBody: responseBody, ResponseSHA256: digestBytes(responseBody)},
		},
	}
	tape, _ = sealModelTape(tape)
	path := filepath.Join(t.TempDir(), "model.tape.json")
	raw, _ := json.Marshal(tape)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	replay, err := newReplayModelTapeController(path, suite, item, agent, 1, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	request, err := http.NewRequest(http.MethodPost, replay.BaseURL()+"/responses", bytes.NewReader(requestBody("b")))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "sequential-operation-b")
	request.Header.Set("Authorization", "Bearer "+replay.Credential())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict || replay.AssertConsumed() == nil {
		t.Fatalf("later sequential group replayed before its predecessor: status=%d", response.StatusCode)
	}
}

func TestFailureResultsRequireSuccessfulProviderResponse(t *testing.T) {
	exchanges := []modelTapeExchange{
		{Sequence: 1, RequestOperation: 1, ResponseStatus: http.StatusTooManyRequests, InjectedFailureID: "transient"},
		{Sequence: 2, RequestOperation: 1, ResponseStatus: http.StatusServiceUnavailable},
		{Sequence: 3, RequestOperation: 2, ResponseStatus: http.StatusOK},
	}
	results := failureResultsFromExchanges(exchanges, []FailureInjectionSpec{{ID: "transient"}})
	if len(results) != 1 || !results[0].Injected || results[0].Recovered {
		t.Fatalf("failed same-operation retry or unrelated success was reported as recovery: %+v", results)
	}
	exchanges = append(exchanges, modelTapeExchange{Sequence: 4, RequestOperation: 1, ResponseStatus: http.StatusOK})
	results = failureResultsFromExchanges(exchanges, []FailureInjectionSpec{{ID: "transient"}})
	if len(results) != 1 || !results[0].Recovered {
		t.Fatalf("successful same-operation provider retry was not reported as recovery: %+v", results)
	}
}

func TestModelResponseUsageNormalizesMessagesCacheTokens(t *testing.T) {
	usage, err := modelResponseUsage([]byte(`{"usage":{"input_tokens":12,"output_tokens":4,"cache_read_input_tokens":30,"cache_creation_input_tokens":8}}`), "messages")
	if err != nil {
		t.Fatal(err)
	}
	if usage.InputTokens != 50 || usage.OutputTokens != 4 || usage.CacheReadTokens != 30 || usage.CacheWriteTokens != 8 {
		t.Fatalf("messages usage was not normalized: %+v", usage)
	}
	total, err := modelResponseUsage([]byte(`{"usage":{"prompt_tokens":50,"completion_tokens":4,"cache_read_tokens":30,"cache_write_tokens":8}}`), "messages")
	if err != nil || total.InputTokens != 50 {
		t.Fatalf("gateway total was double counted: usage=%+v err=%v", total, err)
	}
}

func TestModelResponseUsageNormalizesDeepSeekCacheTokens(t *testing.T) {
	usage, err := modelResponseUsage([]byte(`{"usage":{"prompt_tokens":50,"completion_tokens":4,"prompt_cache_hit_tokens":30,"prompt_cache_miss_tokens":20}}`), "chat_completions")
	if err != nil || usage.InputTokens != 50 || usage.OutputTokens != 4 || usage.CacheReadTokens != 30 || usage.CacheWriteTokens != 0 {
		t.Fatalf("DeepSeek usage was not normalized: usage=%+v err=%v", usage, err)
	}
	for _, raw := range []string{
		`{"usage":{"prompt_tokens":50,"completion_tokens":4,"prompt_cache_hit_tokens":30}}`,
		`{"usage":{"prompt_tokens":50,"completion_tokens":4,"prompt_cache_hit_tokens":30,"prompt_cache_miss_tokens":19}}`,
		`{"usage":{"prompt_tokens":50,"completion_tokens":4,"prompt_cache_hit_tokens":"30","prompt_cache_miss_tokens":20}}`,
		`{"usage":{"prompt_tokens":50,"completion_tokens":4,"cache_read_tokens":0,"prompt_cache_hit_tokens":30,"prompt_cache_miss_tokens":20}}`,
		`{"usage":{"prompt_tokens":50,"completion_tokens":4,"prompt_cache_hit_tokens":30,"prompt_cache_miss_tokens":20,"prompt_tokens_details":{"cached_tokens":29}}}`,
	} {
		if _, err = modelResponseUsage([]byte(raw), "chat_completions"); err == nil {
			t.Fatalf("inconsistent DeepSeek cache usage was accepted: %s", raw)
		}
	}
}

func TestDecodedModelResponseBodySupportsGzipJSONUsage(t *testing.T) {
	raw := []byte(`{"usage":{"prompt_tokens":50,"completion_tokens":4,"prompt_cache_hit_tokens":30,"prompt_cache_miss_tokens":20}}`)
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	decoded, err := decodedModelResponseBody(compressed.Bytes(), map[string][]string{"content-encoding": {"GZip"}})
	if err != nil {
		t.Fatal(err)
	}
	usage, err := modelResponseUsage(decoded, "chat_completions")
	if err != nil || usage.InputTokens != 50 || usage.OutputTokens != 4 || usage.CacheReadTokens != 30 {
		t.Fatalf("gzip response usage was not decoded: usage=%+v err=%v", usage, err)
	}
}

func TestDecodedModelResponseBodyRejectsInvalidEncodings(t *testing.T) {
	tests := []struct {
		name    string
		body    []byte
		headers map[string][]string
	}{
		{name: "unsupported", body: []byte(`{}`), headers: map[string][]string{"Content-Encoding": {"br"}}},
		{name: "stacked", body: []byte(`{}`), headers: map[string][]string{"Content-Encoding": {"br, gzip"}}},
		{name: "malformed gzip", body: []byte(`not-gzip`), headers: map[string][]string{"Content-Encoding": {"gzip"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := decodedModelResponseBody(test.body, test.headers); err == nil {
				t.Fatal("invalid provider encoding was accepted")
			}
		})
	}
}

func TestModelResponseUsageDerivesStreamingUsageAndToolCalls(t *testing.T) {
	tests := []struct {
		name, protocol, body string
		input, output        int64
		toolCalls            int
	}{
		{
			name: "chat completions", protocol: "chat_completions", input: 10, output: 2, toolCalls: 1,
			body: "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-1\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"\"}}]},\"finish_reason\":null}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2}}\n\n" +
				"data: [DONE]\n\n",
		},
		{
			name: "messages", protocol: "messages", input: 10, output: 3, toolCalls: 1,
			body: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":7,\"cache_read_input_tokens\":2,\"cache_creation_input_tokens\":1}}}\n\n" +
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tool-1\",\"name\":\"lookup\",\"input\":{}}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":3}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		},
		{
			name: "responses", protocol: "responses", input: 4, output: 2, toolCalls: 2,
			body: "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp-1\"}}\n\n" +
				"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"fc-1\",\"type\":\"function_call\",\"call_id\":\"call-1\"}}\n\n" +
				"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"id\":\"fc-2\",\"type\":\"function_call\",\"call_id\":\"call-2\"}}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"status\":\"completed\",\"output\":[{\"id\":\"fc-1\",\"type\":\"function_call\",\"call_id\":\"call-1\"},{\"id\":\"fc-2\",\"type\":\"function_call\",\"call_id\":\"call-2\"}],\"usage\":{\"input_tokens\":4,\"output_tokens\":2}}}\n\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			usage, err := modelResponseUsage([]byte(test.body), test.protocol)
			if err != nil || usage.InputTokens != test.input || usage.OutputTokens != test.output || usage.ModelToolCalls != test.toolCalls {
				t.Fatalf("usage=%+v err=%v", usage, err)
			}
		})
	}
}

func TestModelResponseUsageRejectsUnterminatedSSE(t *testing.T) {
	_, err := modelResponseUsage([]byte("data: {\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}\n"), "responses")
	if err == nil || !strings.Contains(err.Error(), "unterminated") {
		t.Fatalf("unterminated SSE accepted: %v", err)
	}
}
