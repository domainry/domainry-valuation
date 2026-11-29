package evaluation

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestModelFailureControllerOwnsInjectionAndRecoveryEvidence(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		call := upstreamCalls.Add(1)
		if request.URL.Path != "/gateway/v1/responses" || request.Header.Get("Authorization") != "Bearer sentinel" {
			t.Errorf("forwarded request changed: path=%s authorization=%q", request.URL.Path, request.Header.Get("Authorization"))
		}
		writer.Header().Set("Content-Type", "application/json")
		if call == 1 {
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":"still unavailable"}`)
			return
		}
		_, _ = io.WriteString(writer, `{"status":"ok"}`)
	}))
	defer upstream.Close()

	controller, err := newModelFailureController(upstream.URL+"/gateway/v1", []FailureInjectionSpec{{ID: "transient-1", Kind: FailureModelHTTP, RequestIndex: 1, StatusCode: 429}})
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	client := &http.Client{}
	request := func(operationKey string) *http.Response {
		req, requestErr := http.NewRequest(http.MethodPost, controller.BaseURL()+"/responses", strings.NewReader(`{}`))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set("Authorization", "Bearer sentinel")
		req.Header.Set("Idempotency-Key", operationKey)
		response, requestErr := client.Do(req)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		return response
	}
	first := request("operation-one")
	_ = first.Body.Close()
	if first.StatusCode != 429 || upstreamCalls.Load() != 0 {
		t.Fatalf("first request was not injected: status=%d upstream=%d", first.StatusCode, upstreamCalls.Load())
	}
	second := request("operation-one")
	_ = second.Body.Close()
	if second.StatusCode != 503 || upstreamCalls.Load() != 1 {
		t.Fatalf("retry was not forwarded: status=%d upstream=%d", second.StatusCode, upstreamCalls.Load())
	}
	results := controller.Results()
	if len(results) != 1 || !results[0].Injected || results[0].Recovered {
		t.Fatalf("failed retry was reported as recovery: %+v", results)
	}
	third := request("unrelated-operation")
	_ = third.Body.Close()
	if third.StatusCode != 200 || upstreamCalls.Load() != 2 {
		t.Fatalf("unrelated operation was not forwarded: status=%d upstream=%d", third.StatusCode, upstreamCalls.Load())
	}
	results = controller.Results()
	if len(results) != 1 || !results[0].Injected || results[0].Recovered {
		t.Fatalf("unrelated success was reported as recovery: %+v", results)
	}
	fourth := request("operation-one")
	_ = fourth.Body.Close()
	if fourth.StatusCode != 200 || upstreamCalls.Load() != 3 {
		t.Fatalf("successful same-operation retry was not forwarded: status=%d upstream=%d", fourth.StatusCode, upstreamCalls.Load())
	}
	results = controller.Results()
	if len(results) != 1 || !results[0].Injected || !results[0].Recovered {
		t.Fatalf("same-operation recovery evidence = %+v", results)
	}
}
