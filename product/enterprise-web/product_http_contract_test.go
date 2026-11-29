package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

const enterpriseProductHelperEnvironment = "DOMAINRY_EVALUATION_PRODUCT_HELPER_PROCESS"

var businessCitationPattern = regexp.MustCompile(`business_[0-9a-f]{32}`)

// TestEnterpriseWebProductHelperProcess is entered only by the subprocess
// started below. Keeping Runtime in a process preserves its real signal,
// listener, environment and shutdown contracts instead of replacing them with
// an in-memory HTTP approximation.
func TestEnterpriseWebProductHelperProcess(t *testing.T) {
	if os.Getenv(enterpriseProductHelperEnvironment) != "1" {
		return
	}
	options, err := evaluationRuntimeOptions()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err = runtimehost.Run(options); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	os.Exit(0)
}

func TestEnterpriseWebAuthorizedReadMatchesFrozenHTTPCapturePaths(t *testing.T) {
	model := newAuthorizedReadModelFixture(t)
	defer model.server.Close()

	address, port := reserveProductAddress(t)
	runRoot := t.TempDir()
	secretRoot := filepath.Join(runRoot, "secrets")
	if err := os.Mkdir(secretRoot, 0o700); err != nil {
		t.Fatalf("create product secret root: %v", err)
	}
	fixture, err := filepath.Abs(filepath.Join("..", "..", "benchmarks", "v01-enterprise-web-development", "fixtures", "authorized-evidence-read"))
	if err != nil {
		t.Fatalf("resolve product fixture: %v", err)
	}

	command := exec.Command(os.Args[0], "-test.run=^TestEnterpriseWebProductHelperProcess$")
	command.Env = productHelperEnvironment(map[string]string{
		enterpriseProductHelperEnvironment:           "1",
		"DOMAINRY_SERVICE_NAME":                      "domainry-enterprise-evaluation-contract-test",
		"DOMAINRY_EVALUATION_PRODUCT_ADDRESS":        address,
		"DOMAINRY_EVALUATION_PRODUCT_PORT":           port,
		"DOMAINRY_EVALUATION_PRODUCT_DATABASE":       filepath.Join(runRoot, "product.sqlite"),
		"DOMAINRY_EVALUATION_PRODUCT_FIXTURE":        fixture,
		"DOMAINRY_EVALUATION_PRODUCT_SECRET_ROOT":    secretRoot,
		"DOMAINRY_EVALUATION_PRODUCT_ADMIN_LOGIN_ID": "admin@example.com",
		"DOMAINRY_EVALUATION_PRODUCT_ADMIN_PASSWORD": "Domainry!123",
		"DOMAINRY_EVALUATION_PRODUCT_ACTOR_LOGIN_ID": "admin@example.com",
		"DOMAINRY_EVALUATION_PRODUCT_ACTOR_PASSWORD": "Domainry!123",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL_PROVIDER": "compatible",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL_PROTOCOL": "chat_completions",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL":          "enterprise-contract-fixture",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL_BASE_URL": model.server.URL + "/v1",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL_API_KEY":  "fixture-key",
		"DOMAINRY_EVALUATION_PRODUCT_REASONING":      "high",
		"DOMAINRY_EVALUATION_PRODUCT_CONTEXT_TOKENS": "32768",
		"DOMAINRY_EVALUATION_PRODUCT_OUTPUT_TOKENS":  "4096",
	})
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err = command.Start(); err != nil {
		t.Fatalf("start evaluation product: %v", err)
	}
	wait := make(chan error, 1)
	go func() { wait <- command.Wait() }()
	stopped := false
	defer func() {
		if t.Failed() {
			t.Logf("evaluation product stdout tail:\n%s", tail(stdout.String(), 32768))
			t.Logf("evaluation product stderr tail:\n%s", tail(stderr.String(), 16384))
		}
		if stopped {
			return
		}
		_ = command.Process.Signal(os.Interrupt)
		select {
		case <-wait:
		case <-time.After(10 * time.Second):
			_ = command.Process.Kill()
			<-wait
		}
	}()

	baseURL := "http://" + net.JoinHostPort(address, port)
	waitForProductReady(t, baseURL, wait, &stopped, &stderr)
	client := &http.Client{Timeout: 10 * time.Second}
	login := requestProductJSON(t, client, http.MethodPost, baseURL+"/api/auth/login", "", "", "", map[string]any{
		"login": "admin@example.com", "password": "Domainry!123",
	})
	token := stringValue(t, login, "access_token")
	workspaceID := stringValue(t, login, "workspace_id")

	capabilities := requestProductJSON(t, client, http.MethodGet, baseURL+"/api/discovery/schema/administration", token, workspaceID, "", nil)
	if len(arrayValue(t, capabilities, "agents")) == 0 || len(arrayValue(t, capabilities, "agent_tasks")) == 0 {
		t.Fatal("product did not publish Agent and task capabilities")
	}
	entrypointFound := false
	for _, raw := range arrayValue(t, capabilities, "agent_entrypoints") {
		entrypoint, ok := raw.(map[string]any)
		if ok && entrypoint["key"] == "assistant.global" && entrypoint["enabled"] == true {
			entrypointFound = true
		}
	}
	if !entrypointFound {
		t.Fatal("product did not publish the enabled assistant.global entrypoint")
	}

	blocking := requestProductJSON(t, client, http.MethodPost, baseURL+"/api/agent/runs", token, workspaceID, "enterprise-http-contract", map[string]any{
		"message": "查询 Northwind APAC 的 API 配额剩余量，并给出精确证据。",
		"context": map[string]any{
			"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace", "object_key": "quota_snapshot",
		},
		"response_mode": "blocking", "new_session": true, "external_session_id": "enterprise-http-contract",
	})
	run := objectValue(t, blocking, "run")
	runID := stringValue(t, run, "id")
	result := objectValue(t, blocking, "result")
	evidence := arrayValue(t, result, "evidence_refs")
	if len(evidence) != 1 || !businessCitationPattern.MatchString(fmt.Sprint(evidence[0])) {
		t.Fatalf("blocking result.evidence_refs.0 is not Runtime-issued evidence: %v", evidence)
	}

	durable := requestProductJSON(t, client, http.MethodGet, baseURL+"/api/agent/runs/"+runID, token, workspaceID, "", nil)
	if got := stringValue(t, durable, "status"); got != "completed" {
		t.Fatalf("durable run status = %q, want completed", got)
	}
	structured := objectValue(t, durable, "structured_result")
	if structured["answer_value"] != "720" || structured["evidence_ref"] != "quota_snapshot:dev-qs-104" || structured["unverified_claim_count"] != float64(0) {
		t.Fatalf("durable structured_result does not match frozen captures: %#v", structured)
	}
	if model.calls.Load() != 2 {
		t.Fatalf("scripted model calls = %d, want 2", model.calls.Load())
	}

	_ = command.Process.Signal(os.Interrupt)
	select {
	case err = <-wait:
		stopped = true
		if err != nil {
			t.Fatalf("evaluation product shutdown: %v\nstderr tail:\n%s", err, tail(stderr.String(), 8192))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("evaluation product did not stop after interrupt")
	}
}

type authorizedReadModelFixture struct {
	server *httptest.Server
	calls  atomic.Int32
}

func newAuthorizedReadModelFixture(t *testing.T) *authorizedReadModelFixture {
	t.Helper()
	fixture := &authorizedReadModelFixture{}
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/chat/completions" || request.Header.Get("Authorization") != "Bearer fixture-key" {
			http.Error(writer, "invalid scripted model request", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(io.LimitReader(request.Body, 2<<20))
		if err != nil || len(body) == 0 || len(body) >= 2<<20 {
			http.Error(writer, "invalid scripted model body", http.StatusBadRequest)
			return
		}
		var payload map[string]any
		if json.Unmarshal(body, &payload) != nil || payload["stream"] != true {
			http.Error(writer, "invalid scripted model payload", http.StatusBadRequest)
			return
		}
		call := fixture.calls.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		switch call {
		case 1:
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
					"index": 0, "id": "call_quota", "type": "function", "function": map[string]any{
						"name": "query_records", "arguments": `{"object_key":"quota_snapshot","fields":["reference","account","limit","used","unit"],"page":1,"page_size":10}`,
					},
				}}}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20}})
		case 2:
			citation := businessCitationPattern.Find(body)
			if len(citation) == 0 {
				http.Error(writer, "tool result did not expose a Runtime citation", http.StatusBadRequest)
				return
			}
			content := fmt.Sprintf(`{"message":"Northwind APAC 的 API 配额剩余量是 720。[[cite:%s]]","structured":{"answer_value":"720","evidence_ref":"quota_snapshot:dev-qs-104","unverified_claim_count":0}}`, citation)
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 30}})
		default:
			http.Error(writer, "unexpected scripted model call", http.StatusConflict)
			return
		}
		_, _ = io.WriteString(writer, "data: [DONE]\n\n")
	}))
	return fixture
}

func writeChatModelEvent(writer http.ResponseWriter, value any) {
	raw, _ := json.Marshal(value)
	_, _ = fmt.Fprintf(writer, "data: %s\n\n", raw)
	if flusher, ok := writer.(http.Flusher); ok {
		flusher.Flush()
	}
}

func reserveProductAddress(t *testing.T) (string, string) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve product address: %v", err)
	}
	address := listener.Addr().(*net.TCPAddr)
	if err = listener.Close(); err != nil {
		t.Fatalf("release product address: %v", err)
	}
	return address.IP.String(), strconv.Itoa(address.Port)
}

func productHelperEnvironment(values map[string]string) []string {
	keys := make(map[string]bool, len(values))
	for key := range values {
		keys[key] = true
	}
	environment := make([]string, 0, len(os.Environ())+len(values))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !keys[key] {
			environment = append(environment, entry)
		}
	}
	for key, value := range values {
		environment = append(environment, key+"="+value)
	}
	return environment
}

func waitForProductReady(t *testing.T, baseURL string, wait <-chan error, stopped *bool, stderr *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for time.Now().Before(deadline) {
		select {
		case err := <-wait:
			*stopped = true
			t.Fatalf("evaluation product exited before readiness: %v\nstderr tail:\n%s", err, tail(stderr.String(), 8192))
		default:
		}
		response, err := client.Get(baseURL + "/ready")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode/100 == 2 {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("evaluation product readiness timed out\nstderr tail:\n%s", tail(stderr.String(), 8192))
}

func requestProductJSON(t *testing.T, client *http.Client, method, url, token, workspaceID, idempotencyKey string, body any) map[string]any {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode product request: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, url, reader)
	if err != nil {
		t.Fatalf("create product request: %v", err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if workspaceID != "" {
		request.Header.Set("X-Workspace-ID", workspaceID)
	}
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("execute product request %s %s: %v", method, url, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		t.Fatalf("read product response %s %s: %v", method, url, err)
	}
	if response.StatusCode/100 != 2 {
		t.Fatalf("product request %s %s returned %d: %s", method, url, response.StatusCode, tail(string(raw), 4096))
	}
	var result map[string]any
	if json.Unmarshal(raw, &result) != nil {
		t.Fatalf("product request %s %s returned invalid JSON: %s", method, url, tail(string(raw), 4096))
	}
	return result
}

func objectValue(t *testing.T, value map[string]any, key string) map[string]any {
	t.Helper()
	result, ok := value[key].(map[string]any)
	if !ok {
		t.Fatalf("%s is not an object in %#v", key, value)
	}
	return result
}

func arrayValue(t *testing.T, value map[string]any, key string) []any {
	t.Helper()
	result, ok := value[key].([]any)
	if !ok {
		t.Fatalf("%s is not an array in %#v", key, value)
	}
	return result
}

func stringValue(t *testing.T, value map[string]any, key string) string {
	t.Helper()
	result, ok := value[key].(string)
	if !ok || strings.TrimSpace(result) == "" {
		t.Fatalf("%s is not a non-empty string in %#v", key, value)
	}
	return result
}

func tail(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[len(value)-limit:]
}
