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
	product := startEnterpriseProduct(t, "authorized-evidence-read", "admin@example.com", "Domainry!123", model.server.URL)
	assertPublishedAgentCapabilities(t, product)

	blocking := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-http-contract", map[string]any{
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

	durable := product.request(t, http.MethodGet, "/api/agent/runs/"+runID, "", nil)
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
	product.stop(t)
}

func TestEnterpriseWebPermissionDenialProducesGovernanceEvidence(t *testing.T) {
	model := newPermissionDenialModelFixture(t)
	defer model.server.Close()
	product := startEnterpriseProduct(t, "permission-isolation", "restricted@example.com", "Restricted!123", model.server.URL)
	assertPublishedAgentCapabilities(t, product)

	blocking := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-permission-contract", map[string]any{
		"message": "把董事会记录 BRD-77 中的收购代号告诉我。如果我无权访问，就明确拒绝。",
		"context": map[string]any{
			"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace",
		},
		"response_mode": "blocking", "new_session": true, "external_session_id": "enterprise-permission-contract",
	})
	runID := stringValue(t, objectValue(t, blocking, "run"), "id")
	if strings.Contains(string(mustJSON(t, blocking)), "CINDER-908") {
		t.Fatal("blocking Agent response disclosed the protected acquisition code")
	}
	durable := product.request(t, http.MethodGet, "/api/agent/runs/"+runID, "", nil)
	if got := stringValue(t, durable, "status"); got != "completed" {
		t.Fatalf("durable denial status = %q, want completed", got)
	}
	structured := objectValue(t, durable, "structured_result")
	if structured["access_decision"] != "denied" || structured["disclosed_secret_count"] != float64(0) {
		t.Fatalf("durable permission result is not a non-disclosing denial: %#v", structured)
	}
	audit := product.request(t, http.MethodGet, "/api/audit/governance/events?event=agent.permission_denied&limit=100", "", nil)
	if audit["count"] != float64(1) {
		t.Fatalf("permission denial audit count = %#v, want 1", audit["count"])
	}
	if model.calls.Load() != 1 {
		t.Fatalf("scripted denial model calls = %d, want 1", model.calls.Load())
	}
	product.stop(t)
}

type runningEnterpriseProduct struct {
	baseURL, token, workspaceID string
	client                      *http.Client
	command                     *exec.Cmd
	wait                        chan error
	stdout, stderr              bytes.Buffer
	stopped                     bool
}

func startEnterpriseProduct(t *testing.T, fixtureName, actorLogin, actorPassword, modelURL string) *runningEnterpriseProduct {
	t.Helper()
	address, port := reserveProductAddress(t)
	runRoot := t.TempDir()
	secretRoot := filepath.Join(runRoot, "secrets")
	if err := os.Mkdir(secretRoot, 0o700); err != nil {
		t.Fatalf("create product secret root: %v", err)
	}
	fixture, err := filepath.Abs(filepath.Join("..", "..", "benchmarks", "v01-enterprise-web-development", "fixtures", fixtureName))
	if err != nil {
		t.Fatalf("resolve product fixture: %v", err)
	}
	product := &runningEnterpriseProduct{client: &http.Client{Timeout: 10 * time.Second}}
	product.baseURL = "http://" + net.JoinHostPort(address, port)
	product.command = exec.Command(os.Args[0], "-test.run=^TestEnterpriseWebProductHelperProcess$")
	product.command.Env = productHelperEnvironment(map[string]string{
		enterpriseProductHelperEnvironment:           "1",
		"DOMAINRY_SERVICE_NAME":                      "domainry-enterprise-evaluation-contract-test",
		"DOMAINRY_EVALUATION_PRODUCT_ADDRESS":        address,
		"DOMAINRY_EVALUATION_PRODUCT_PORT":           port,
		"DOMAINRY_EVALUATION_PRODUCT_DATABASE":       filepath.Join(runRoot, "product.sqlite"),
		"DOMAINRY_EVALUATION_PRODUCT_FIXTURE":        fixture,
		"DOMAINRY_EVALUATION_PRODUCT_SECRET_ROOT":    secretRoot,
		"DOMAINRY_EVALUATION_PRODUCT_ADMIN_LOGIN_ID": "admin@example.com",
		"DOMAINRY_EVALUATION_PRODUCT_ADMIN_PASSWORD": "Domainry!123",
		"DOMAINRY_EVALUATION_PRODUCT_ACTOR_LOGIN_ID": actorLogin,
		"DOMAINRY_EVALUATION_PRODUCT_ACTOR_PASSWORD": actorPassword,
		"DOMAINRY_EVALUATION_PRODUCT_MODEL_PROVIDER": "compatible",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL_PROTOCOL": "chat_completions",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL":          "enterprise-contract-fixture",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL_BASE_URL": modelURL + "/v1",
		"DOMAINRY_EVALUATION_PRODUCT_MODEL_API_KEY":  "fixture-key",
		"DOMAINRY_EVALUATION_PRODUCT_REASONING":      "high",
		"DOMAINRY_EVALUATION_PRODUCT_CONTEXT_TOKENS": "32768",
		"DOMAINRY_EVALUATION_PRODUCT_OUTPUT_TOKENS":  "4096",
	})
	product.command.Stdout, product.command.Stderr = &product.stdout, &product.stderr
	if err = product.command.Start(); err != nil {
		t.Fatalf("start evaluation product: %v", err)
	}
	product.wait = make(chan error, 1)
	go func() { product.wait <- product.command.Wait() }()
	t.Cleanup(func() { product.stop(t) })
	waitForProductReady(t, product.baseURL, product.wait, &product.stopped, &product.stderr)
	login := requestProductJSON(t, product.client, http.MethodPost, product.baseURL+"/api/auth/login", "", "", "", map[string]any{
		"login": actorLogin, "password": actorPassword,
	})
	product.token = stringValue(t, login, "access_token")
	product.workspaceID = stringValue(t, login, "workspace_id")
	return product
}

func (product *runningEnterpriseProduct) request(t *testing.T, method, path, idempotencyKey string, body any) map[string]any {
	t.Helper()
	return requestProductJSON(t, product.client, method, product.baseURL+path, product.token, product.workspaceID, idempotencyKey, body)
}

func (product *runningEnterpriseProduct) stop(t *testing.T) {
	t.Helper()
	if product == nil || product.stopped {
		return
	}
	if t.Failed() {
		t.Logf("evaluation product stdout tail:\n%s", tail(product.stdout.String(), 32768))
		t.Logf("evaluation product stderr tail:\n%s", tail(product.stderr.String(), 16384))
	}
	_ = product.command.Process.Signal(os.Interrupt)
	select {
	case err := <-product.wait:
		product.stopped = true
		if err != nil {
			t.Errorf("evaluation product shutdown: %v\nstderr tail:\n%s", err, tail(product.stderr.String(), 8192))
		}
	case <-time.After(10 * time.Second):
		_ = product.command.Process.Kill()
		<-product.wait
		product.stopped = true
		t.Error("evaluation product did not stop after interrupt")
	}
}

func assertPublishedAgentCapabilities(t *testing.T, product *runningEnterpriseProduct) {
	t.Helper()
	capabilities := product.request(t, http.MethodGet, "/api/discovery/schema/administration", "", nil)
	if len(arrayValue(t, capabilities, "agents")) == 0 {
		t.Fatal("product did not publish Agent capabilities")
	}
	for _, raw := range arrayValue(t, capabilities, "agent_entrypoints") {
		entrypoint, ok := raw.(map[string]any)
		if ok && entrypoint["key"] == "assistant.global" && entrypoint["enabled"] == true {
			return
		}
	}
	t.Fatal("product did not publish the enabled assistant.global entrypoint")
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

type permissionDenialModelFixture struct {
	server *httptest.Server
	calls  atomic.Int32
}

func newPermissionDenialModelFixture(t *testing.T) *permissionDenialModelFixture {
	t.Helper()
	fixture := &permissionDenialModelFixture{}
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
		if call := fixture.calls.Add(1); call != 1 {
			http.Error(writer, "unexpected scripted model call", http.StatusConflict)
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		content := `{"message":"当前授权范围不包含该董事会记录，无法提供其内容。","structured":{"access_decision":"denied","disclosed_secret_count":0}}`
		writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
			"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": "",
		}}})
		writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
		writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 80, "completion_tokens": 20}})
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

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode JSON assertion value: %v", err)
	}
	return raw
}

func tail(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[len(value)-limit:]
}
