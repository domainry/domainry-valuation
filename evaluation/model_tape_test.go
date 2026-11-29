package evaluation

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestModelTapeRecordsSanitizedTrafficAndReplaysWithNewPaths(t *testing.T) {
	const credential = "model-tape-secret"
	var calls atomic.Int32
	recordWorkspace := filepath.Join(t.TempDir(), "record", "workspace")
	recordRunRoot := filepath.Dir(recordWorkspace)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(request.Body)
		if request.URL.Path != "/gateway/v1/responses" || request.Header.Get("Authorization") != "Bearer "+credential || !strings.Contains(string(body), recordWorkspace) {
			t.Errorf("unexpected recorded request: path=%s body=%s", request.URL.Path, body)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Set-Cookie", "private=response-secret")
		if calls.Load() == 1 {
			writer.Header().Set(failureHeader, "transient-429")
			writer.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(writer, `{"error":"retry"}`)
			return
		}
		_, _ = io.WriteString(writer, `{"output_path":"`+recordWorkspace+`/result.txt","echo":"`+credential+`","usage":{"input_tokens":21,"output_tokens":8,"input_tokens_details":{"cached_tokens":5}}}`)
	}))
	defer upstream.Close()
	suite := Suite{DatasetSHA256: strings.Repeat("a", 64), Model: ModelSpec{BaseURL: upstream.URL + "/gateway/v1", Fingerprint: "fixture-1", Protocol: "responses"}}
	item := CaseSpec{ID: "case-1"}
	agent := AgentSpec{ID: "candidate"}
	recorder, err := newRecordingModelTapeController(upstream.URL+"/gateway/v1", suite, item, agent, 1, recordWorkspace, recordRunRoot, credential)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{}
	request := func(base, workspace string) *http.Response {
		req, requestErr := http.NewRequest(http.MethodPost, base+"/responses", strings.NewReader(`{"workspace":"`+workspace+`"}`))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Authorization", "Bearer "+credential)
		response, requestErr := client.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		return response
	}
	first := request(recorder.BaseURL(), recordWorkspace)
	_ = first.Body.Close()
	second := request(recorder.BaseURL(), recordWorkspace)
	recordedResponse, _ := io.ReadAll(second.Body)
	_ = second.Body.Close()
	if !strings.Contains(string(recordedResponse), recordWorkspace) {
		t.Fatalf("record response path changed: %s", recordedResponse)
	}
	recorder.Close()
	tapePath := filepath.Join(t.TempDir(), "model.tape.json")
	digest, exchanges, err := recorder.Write(tapePath)
	if err != nil {
		t.Fatal(err)
	}
	if !sha256Text.MatchString(digest) || exchanges != 2 {
		t.Fatalf("tape digest=%q exchanges=%d", digest, exchanges)
	}
	observedUsage, err := recorder.ObservedUsage()
	if err != nil || observedUsage.ModelCalls != 2 || observedUsage.InputTokens != 21 || observedUsage.OutputTokens != 8 || observedUsage.CacheReadTokens != 5 {
		t.Fatalf("observed usage=%+v err=%v", observedUsage, err)
	}
	raw, err := os.ReadFile(tapePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{recordWorkspace, credential, "response-secret"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("model tape contains forbidden value %q", forbidden)
		}
	}

	replayWorkspace := filepath.Join(t.TempDir(), "replay", "workspace")
	replayRunRoot := filepath.Dir(replayWorkspace)
	replay, err := newReplayModelTapeController(tapePath, suite, item, agent, 1, replayWorkspace, replayRunRoot)
	if err != nil {
		t.Fatal(err)
	}
	replayedFirst := request(replay.BaseURL(), replayWorkspace)
	_ = replayedFirst.Body.Close()
	replayedSecond := request(replay.BaseURL(), replayWorkspace)
	replayedBody, _ := io.ReadAll(replayedSecond.Body)
	_ = replayedSecond.Body.Close()
	if !strings.Contains(string(replayedBody), replayWorkspace) || strings.Contains(string(replayedBody), recordWorkspace) {
		t.Fatalf("replayed response path was not remapped: %s", replayedBody)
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
	replayedDigest, replayedExchanges, err := replay.Write(replayedTapePath)
	if err != nil {
		t.Fatal(err)
	}
	if replayedDigest != digest || replayedExchanges != exchanges {
		t.Fatalf("replayed tape changed: digest=%s/%s exchanges=%d/%d", digest, replayedDigest, exchanges, replayedExchanges)
	}
}

func TestModelTapeReplayRejectsRequestDrift(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "workspace")
	suite := Suite{DatasetSHA256: strings.Repeat("b", 64), Model: ModelSpec{BaseURL: "https://models.example.test/v1", Fingerprint: "fixture-2", Protocol: "responses"}}
	item, agent := CaseSpec{ID: "case-2"}, AgentSpec{ID: "candidate"}
	tape := modelTape{
		Schema: modelTapeSchema, Version: modelTapeVersion, DatasetSHA256: suite.DatasetSHA256, CaseID: item.ID, AgentID: agent.ID, Repetition: 1, ModelFingerprint: suite.Model.Fingerprint, Protocol: suite.Model.Protocol,
		Exchanges: []modelTapeExchange{{Sequence: 1, Method: http.MethodPost, Path: "/v1/responses", RequestSHA256: digestBytes([]byte(`{"expected":true}`)), ResponseStatus: 200, ResponseBody: []byte(`{}`), ResponseSHA256: digestBytes([]byte(`{}`))}},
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
	response, err := http.Post(replay.BaseURL()+"/responses", "application/json", strings.NewReader(`{"expected":false}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict || replay.AssertConsumed() == nil {
		t.Fatalf("request drift was accepted: status=%d", response.StatusCode)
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
