package evaluation

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	modelTapeSchema             = "domainry_evaluation_model_tape"
	modelTapeVersion            = 27
	maxModelTapeBody            = 16 * 1024 * 1024
	maxOperationKeyBytes        = 512
	failureHeader               = "X-Domainry-Evaluation-Failure-ID"
	workspaceMarker             = "${DOMAINRY_EVALUATION_WORKSPACE}"
	runRootMarker               = "${DOMAINRY_EVALUATION_RUN_ROOT}"
	modelOperationAuxiliary     = "auxiliary"
	modelOperationExecutionStep = "execution_step"
)

var (
	errModelCallLimit            = errors.New("evaluation model request exceeds frozen model call limit")
	errModelOperationConflict    = errors.New("evaluation model request reused an operation identity with different content")
	errModelConcurrentIdentity   = errors.New("evaluation model request has an ambiguous concurrent operation identity")
	conversationStepOperation    = regexp.MustCompile(`^conversation:[^:]+:step:(0|[1-9][0-9]*)$`)
	conversationReplyOperation   = regexp.MustCompile(`^conversation:[^:]+:[0-9a-f]{64}$`)
	taskStepOperation            = regexp.MustCompile(`^agent-task-attempt:[0-9a-f]{64}(:step:(0|[1-9][0-9]*)|:format:[1-9][0-9]*)?$`)
	conversationPlanOperation    = regexp.MustCompile(`^conversation:[^:]+:plan$`)
	conversationSummaryOperation = regexp.MustCompile(`^summary:[^:]+:[0-9a-f]{64}:(memory|state)$`)
	conversationMemoryOperation  = regexp.MustCompile(`^memory-candidates:[^:]+$`)
	memoryRankOperation          = regexp.MustCompile(`^memory-rank:[0-9a-f]{32}$`)
	taskMemoryOperation          = regexp.MustCompile(`^agent-task-attempt:[0-9a-f]{64}:memory-candidates:0$`)
)

const (
	modelRejectionOperationConflict  = "operation_identity_conflict"
	modelRejectionConcurrentIdentity = "concurrent_operation_identity"
)

type modelTape struct {
	Schema                      string              `json:"schema"`
	Version                     int                 `json:"version"`
	DatasetSHA256               string              `json:"dataset_sha256"`
	MethodSHA256                string              `json:"method_sha256"`
	SuiteSHA256                 string              `json:"suite_sha256"`
	CaseID                      string              `json:"case_id"`
	AgentID                     string              `json:"agent_id"`
	Repetition                  int                 `json:"repetition"`
	Model                       string              `json:"model"`
	ModelFingerprint            string              `json:"model_fingerprint"`
	Reasoning                   string              `json:"reasoning_effort"`
	Protocol                    string              `json:"protocol"`
	MaxModelCalls               int                 `json:"max_model_calls"`
	MaxOutputTokens             int                 `json:"max_output_tokens"`
	AttemptDurationMillis       int64               `json:"attempt_end_to_end_duration_ms"`
	TaskStartOffsetMicros       int64               `json:"task_start_offset_micros"`
	TaskDurationMicros          int64               `json:"task_duration_micros"`
	TaskDurationMillis          int64               `json:"task_end_to_end_duration_ms"`
	ModelWaitMillis             int64               `json:"model_wait_ms"`
	HarnessDurationMillis       int64               `json:"task_harness_duration_ms"`
	OrchestrationDurationMillis int64               `json:"evaluator_orchestration_duration_ms"`
	Exchanges                   []modelTapeExchange `json:"exchanges"`
	EvidenceSHA256              string              `json:"evidence_sha256"`
}

type modelTapeExchange struct {
	Sequence                int                 `json:"sequence"`
	ConcurrencyGroup        int                 `json:"concurrency_group"`
	Method                  string              `json:"method"`
	Path                    string              `json:"path"`
	RequestModel            string              `json:"request_model"`
	RequestReasoning        string              `json:"request_reasoning_effort"`
	RequestMaxOutput        int64               `json:"request_max_output_tokens"`
	RequestOperation        int                 `json:"request_operation"`
	RequestKind             string              `json:"request_kind"`
	RequestSHA256           string              `json:"request_sha256"`
	ModelWaitStartMicros    int64               `json:"model_wait_start_offset_micros"`
	ModelWaitDurationMicros int64               `json:"model_wait_duration_micros"`
	ResponseStatus          int                 `json:"response_status"`
	ResponseHeaders         map[string][]string `json:"response_headers,omitempty"`
	ResponseBody            []byte              `json:"response_body"`
	ResponseSHA256          string              `json:"response_sha256"`
	InjectedFailureID       string              `json:"injected_failure_id,omitempty"`
	RejectionCode           string              `json:"rejection_code,omitempty"`
}

type modelTapeController struct {
	mu                   sync.Mutex
	server               *httptest.Server
	closeOnce            sync.Once
	mode                 string
	upstream             *url.URL
	basePath             string
	expectedPath         string
	workspace            string
	runRoot              string
	credential           string
	proxyCredential      string
	tape                 modelTape
	next                 int
	inFlight             int
	recordGroup          int
	consumed             []bool
	recordOperationByKey map[string]int
	recordSHAByKey       map[string]string
	recordSHAByOperation map[int]string
	activeOperations     map[int]int
	replayOperationByKey map[string]int
	replayKeyByOperation map[int]string
	replaySHAByKey       map[string]string
	strictOperationKinds bool
	firstErr             error
	traceContext         context.Context
	traceProvider        string
	recordEpoch          time.Time
}

type modelTapeTiming struct {
	AttemptDurationMillis       int64
	TaskDurationMillis          int64
	ModelWaitMillis             int64
	HarnessDurationMillis       int64
	OrchestrationDurationMillis int64
}

type modelTapeTimingInput struct {
	AttemptDurationMillis int64
	TaskStartOffsetMicros int64
	TaskDurationMicros    int64
}

func captureModelTapeTiming(controller *modelTapeController, attemptStarted, taskStarted, taskEnded, attemptEnded time.Time) (modelTapeTimingInput, error) {
	if attemptStarted.IsZero() || attemptEnded.Before(attemptStarted) || taskStarted.IsZero() != taskEnded.IsZero() ||
		(!taskStarted.IsZero() && (taskStarted.Before(attemptStarted) || taskEnded.Before(taskStarted) || attemptEnded.Before(taskEnded))) {
		return modelTapeTimingInput{}, fmt.Errorf("evaluation timing boundaries are invalid")
	}
	input := modelTapeTimingInput{AttemptDurationMillis: attemptEnded.Sub(attemptStarted).Milliseconds()}
	if taskStarted.IsZero() {
		return input, nil
	}
	input.TaskDurationMicros = taskEnded.Sub(taskStarted).Microseconds()
	if controller != nil && controller.mode == ModelModeRecord {
		input.TaskStartOffsetMicros = taskStarted.Sub(controller.recordEpoch).Microseconds()
		if input.TaskStartOffsetMicros < 0 {
			return modelTapeTimingInput{}, fmt.Errorf("evaluation task started before the model tape clock")
		}
	}
	return input, nil
}

func newRecordingModelTapeController(rawUpstream string, suite Suite, item CaseSpec, agent AgentSpec, repetition int, workspace, runRoot, credential string, traceContexts ...context.Context) (*modelTapeController, error) {
	upstream, err := parseTapeEndpoint(rawUpstream)
	if err != nil {
		return nil, err
	}
	original, err := parseTapeEndpoint(suite.Model.BaseURL)
	if err != nil {
		return nil, err
	}
	suiteSHA256, err := SuiteSHA256(suite)
	if err != nil {
		return nil, fmt.Errorf("hash evaluation suite for model tape: %w", err)
	}
	expectedPath, err := modelProtocolEndpointPath(original.EscapedPath(), suite.Model.Protocol)
	if err != nil {
		return nil, err
	}
	proxyCredential, err := newModelProxyCredential()
	if err != nil {
		return nil, err
	}
	traceContext := context.Background()
	if len(traceContexts) > 0 && traceContexts[0] != nil {
		traceContext = traceContexts[0]
	}
	controller := &modelTapeController{
		mode: ModelModeRecord, upstream: upstream, basePath: original.EscapedPath(), expectedPath: expectedPath, workspace: workspace, runRoot: runRoot, credential: credential, proxyCredential: proxyCredential,
		tape:                 modelTape{Schema: modelTapeSchema, Version: modelTapeVersion, DatasetSHA256: suite.DatasetSHA256, MethodSHA256: suite.MethodSHA256, SuiteSHA256: suiteSHA256, CaseID: item.ID, AgentID: agent.ID, Repetition: repetition, Model: suite.Model.Model, ModelFingerprint: suite.Model.Fingerprint, Reasoning: suite.Model.Reasoning, Protocol: suite.Model.Protocol, MaxModelCalls: suite.Budget.MaxModelCalls, MaxOutputTokens: suite.Model.OutputTokens},
		recordOperationByKey: map[string]int{}, recordSHAByKey: map[string]string{}, recordSHAByOperation: map[int]string{}, activeOperations: map[int]int{},
		traceContext: traceContext, traceProvider: suite.Model.Provider, recordEpoch: time.Now(), strictOperationKinds: suite.Surface == SurfaceWeb,
	}
	controller.server = httptest.NewServer(http.HandlerFunc(controller.record))
	return controller, nil
}

func newReplayModelTapeController(path string, suite Suite, item CaseSpec, agent AgentSpec, repetition int, workspace, runRoot string, traceContexts ...context.Context) (*modelTapeController, error) {
	if _, err := FileSHA256(path); err != nil {
		return nil, fmt.Errorf("validate evaluation model tape file: %w", err)
	}
	var tape modelTape
	if err := decodeStrictJSONFile(path, &tape); err != nil {
		return nil, fmt.Errorf("read evaluation model tape: %w", err)
	}
	if err := validateModelTape(tape, suite, item, agent, repetition); err != nil {
		return nil, err
	}
	original, err := parseTapeEndpoint(suite.Model.BaseURL)
	if err != nil {
		return nil, err
	}
	expectedPath, err := modelProtocolEndpointPath(original.EscapedPath(), suite.Model.Protocol)
	if err != nil {
		return nil, err
	}
	proxyCredential, err := newModelProxyCredential()
	if err != nil {
		return nil, err
	}
	traceContext := context.Background()
	if len(traceContexts) > 0 && traceContexts[0] != nil {
		traceContext = traceContexts[0]
	}
	controller := &modelTapeController{
		mode: ModelModeReplay, basePath: original.EscapedPath(), expectedPath: expectedPath, workspace: workspace, runRoot: runRoot, proxyCredential: proxyCredential, tape: tape, consumed: make([]bool, len(tape.Exchanges)),
		replayOperationByKey: map[string]int{}, replayKeyByOperation: map[int]string{}, replaySHAByKey: map[string]string{},
		traceContext: traceContext, traceProvider: suite.Model.Provider, strictOperationKinds: suite.Surface == SurfaceWeb,
	}
	controller.server = httptest.NewServer(http.HandlerFunc(controller.replay))
	return controller, nil
}

func parseTapeEndpoint(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("evaluation model tape endpoint is invalid")
	}
	return parsed, nil
}

func newModelProxyCredential() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("create evaluation model proxy credential: %w", err)
	}
	return "domainry-evaluation-proxy-" + hex.EncodeToString(random), nil
}

func hasModelProxyCredential(headers http.Header, credential string) bool {
	if credential == "" {
		return false
	}
	for name, values := range headers {
		if !isModelCredentialHeader(name) {
			continue
		}
		for _, value := range values {
			if modelCredentialValue(value, credential) {
				return true
			}
		}
	}
	return false
}

func rewriteModelProxyCredential(headers http.Header, proxyCredential, upstreamCredential string) error {
	if proxyCredential == "" || upstreamCredential == "" {
		return errors.New("evaluation model proxy credential is unavailable")
	}
	rewritten := false
	for name, values := range headers {
		if !isModelCredentialHeader(name) {
			continue
		}
		for index, value := range values {
			switch {
			case value == proxyCredential:
				values[index] = upstreamCredential
				rewritten = true
			case len(value) > len("Bearer ") && strings.EqualFold(value[:len("Bearer ")], "Bearer ") && value[len("Bearer "):] == proxyCredential:
				values[index] = value[:len("Bearer ")] + upstreamCredential
				rewritten = true
			}
		}
		headers[name] = values
	}
	if !rewritten {
		return errors.New("evaluation model proxy credential is invalid")
	}
	return nil
}

func modelCredentialValue(value, credential string) bool {
	return value == credential || len(value) > len("Bearer ") && strings.EqualFold(value[:len("Bearer ")], "Bearer ") && value[len("Bearer "):] == credential
}

func isModelCredentialHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Authorization", "Api-Key", "X-Api-Key", "X-Goog-Api-Key":
		return true
	default:
		return false
	}
}

func (controller *modelTapeController) BaseURL() string {
	return controller.server.URL + controller.basePath
}

func (controller *modelTapeController) Credential() string {
	return controller.proxyCredential
}

func (controller *modelTapeController) Close() {
	controller.closeOnce.Do(func() { controller.server.Close() })
}

func (controller *modelTapeController) record(writer http.ResponseWriter, request *http.Request) {
	body, err := readBoundedBody(request.Body)
	if err != nil {
		controller.fail(writer, http.StatusRequestEntityTooLarge, err)
		return
	}
	identity, err := controller.validateRequest(request, body)
	if err != nil {
		controller.fail(writer, http.StatusBadRequest, err)
		return
	}
	request.Body = io.NopCloser(bytes.NewReader(body))
	normalizedRequest, volatileBindings, err := controller.normalizeRequest(body)
	if err != nil {
		controller.fail(writer, http.StatusBadRequest, err)
		return
	}
	requestSHA256 := digestBytes(normalizedRequest)
	sequence, concurrencyGroup, requestOperation, err := controller.reserveSequence(identity.OperationKey, requestSHA256)
	if err != nil {
		status := http.StatusTooManyRequests
		rejectionCode := ""
		if errors.Is(err, errModelOperationConflict) || errors.Is(err, errModelConcurrentIdentity) {
			status = http.StatusConflict
			if errors.Is(err, errModelOperationConflict) {
				rejectionCode = modelRejectionOperationConflict
			} else {
				rejectionCode = modelRejectionConcurrentIdentity
			}
		}
		if rejectionCode != "" && sequence > 0 && requestOperation > 0 {
			responseHeaders := map[string][]string{"Content-Type": {"application/json"}}
			rawResponse := []byte(`{"error":{"type":"evaluation_model_request_rejected"}}`)
			exchange := modelTapeExchange{
				Sequence: sequence, ConcurrencyGroup: concurrencyGroup, Method: request.Method, Path: request.URL.RequestURI(),
				RequestModel: identity.Model, RequestReasoning: identity.Reasoning, RequestMaxOutput: identity.MaxOutputTokens, RequestOperation: requestOperation, RequestKind: identity.OperationKind,
				RequestSHA256: requestSHA256, ResponseStatus: status, ResponseHeaders: controller.normalizeHeaders(responseHeaders, volatileBindings),
				ResponseBody: controller.normalizeResponse(rawResponse, volatileBindings), RejectionCode: rejectionCode,
			}
			exchange.ResponseSHA256 = digestBytes(exchange.ResponseBody)
			controller.addExchange(exchange)
			writeProxyResponse(writer, status, responseHeaders, rawResponse)
			return
		}
		controller.fail(writer, status, err)
		return
	}
	defer controller.finishRequest(requestOperation)
	exchange := modelTapeExchange{
		Sequence: sequence, ConcurrencyGroup: concurrencyGroup, Method: request.Method, Path: request.URL.RequestURI(),
		RequestModel: identity.Model, RequestReasoning: identity.Reasoning, RequestMaxOutput: identity.MaxOutputTokens, RequestOperation: requestOperation, RequestKind: identity.OperationKind,
		RequestSHA256: requestSHA256,
	}
	modelSpan := startModelTrace(controller.traceContext, controller.traceProvider, identity.Model, sequence)
	var modelTraceErr error
	defer func() { finishModelTrace(modelSpan, exchange.ResponseStatus, modelTraceErr) }()
	outgoing := request.Clone(request.Context())
	outgoing.RequestURI = ""
	outgoing.URL.Scheme, outgoing.URL.Host = controller.upstream.Scheme, controller.upstream.Host
	outgoing.Host = controller.upstream.Host
	outgoing.Body = io.NopCloser(bytes.NewReader(body))
	if err = rewriteModelProxyCredential(outgoing.Header, controller.proxyCredential, controller.credential); err != nil {
		modelTraceErr = err
		controller.setError(err)
		controller.fail(writer, http.StatusUnauthorized, err)
		return
	}
	modelWaitStarted := time.Now()
	exchange.ModelWaitStartMicros = modelWaitStarted.Sub(controller.recordEpoch).Microseconds()
	response, roundTripErr := http.DefaultTransport.RoundTrip(outgoing)
	modelTraceErr = roundTripErr
	var responseHeaders map[string][]string
	if roundTripErr != nil {
		exchange.ResponseStatus = http.StatusBadGateway
		responseHeaders = map[string][]string{"Content-Type": {"application/json"}}
		exchange.ResponseBody = []byte(`{"error":{"type":"evaluation_upstream_unavailable"}}`)
	} else {
		exchange.ResponseStatus = response.StatusCode
		responseHeaders = safeResponseHeaders(response.Header)
		exchange.InjectedFailureID = response.Header.Get(failureHeader)
		exchange.ResponseBody, err = readBoundedBody(response.Body)
		_ = response.Body.Close()
		if err != nil {
			modelTraceErr = err
			controller.setError(err)
			controller.fail(writer, http.StatusBadGateway, err)
			return
		}
	}
	exchange.ModelWaitDurationMicros = time.Since(modelWaitStarted).Microseconds()
	rawResponse := append([]byte(nil), exchange.ResponseBody...)
	// Canonical tapes store decoded provider bodies. Otherwise a gzip envelope
	// hides request-local IDs from volatility normalization and replay can leak
	// a recorded citation or record ID into a fresh product run.
	exchange.ResponseBody, err = decodedModelResponseBody(exchange.ResponseBody, responseHeaders)
	if err != nil {
		modelTraceErr = err
		controller.setError(err)
		controller.fail(writer, http.StatusBadGateway, err)
		return
	}
	exchange.ResponseHeaders = controller.normalizeHeaders(decodedModelResponseHeaders(responseHeaders), volatileBindings)
	exchange.ResponseBody, err = controller.normalizeResponseBody(exchange.ResponseBody, volatileBindings)
	if err != nil {
		modelTraceErr = err
		controller.setError(err)
		controller.fail(writer, http.StatusBadGateway, err)
		return
	}
	exchange.ResponseSHA256 = digestBytes(exchange.ResponseBody)
	controller.addExchange(exchange)
	writeProxyResponse(writer, exchange.ResponseStatus, mapHeaderValues(responseHeaders, controller.redactCredentials), controller.redactCredentials(rawResponse))
}

func (controller *modelTapeController) replay(writer http.ResponseWriter, request *http.Request) {
	body, err := readBoundedBody(request.Body)
	if err != nil {
		controller.fail(writer, http.StatusRequestEntityTooLarge, err)
		return
	}
	identity, err := controller.validateRequest(request, body)
	if err != nil {
		controller.fail(writer, http.StatusBadRequest, err)
		return
	}
	controller.mu.Lock()
	if controller.next >= len(controller.tape.Exchanges) {
		controller.firstErrorLocked(fmt.Errorf("evaluation model replay received an unexpected request %d", controller.next+1))
		controller.mu.Unlock()
		controller.fail(writer, http.StatusConflict, errors.New("model replay exhausted"))
		return
	}
	normalizedRequest, volatileBindings, err := controller.normalizeRequest(body)
	if err != nil {
		controller.mu.Unlock()
		controller.fail(writer, http.StatusBadRequest, err)
		return
	}
	actualDigest := digestBytes(normalizedRequest)
	activeGroup := 0
	for index, exchange := range controller.tape.Exchanges {
		if !controller.consumed[index] {
			activeGroup = exchange.ConcurrencyGroup
			break
		}
	}
	matched := -1
	for index, exchange := range controller.tape.Exchanges {
		if controller.consumed[index] || exchange.ConcurrencyGroup != activeGroup {
			continue
		}
		if exchange.Method == request.Method && exchange.Path == request.URL.RequestURI() && exchange.RequestModel == identity.Model && exchange.RequestReasoning == identity.Reasoning && exchange.RequestMaxOutput == identity.MaxOutputTokens && exchange.RequestKind == identity.OperationKind && exchange.RequestSHA256 == actualDigest && controller.replayOperationCompatibleLocked(identity.OperationKey, actualDigest, exchange) {
			matched = index
			break
		}
	}
	if matched < 0 {
		expected := make([]string, 0)
		for index, exchange := range controller.tape.Exchanges {
			if !controller.consumed[index] && exchange.ConcurrencyGroup == activeGroup {
				expected = append(expected, exchange.RequestSHA256)
			}
		}
		controller.firstErrorLocked(fmt.Errorf("evaluation model replay request %d drifted from concurrency group %d: actual=%s expected=%s", controller.next+1, activeGroup, actualDigest, strings.Join(expected, ",")))
		controller.mu.Unlock()
		controller.fail(writer, http.StatusConflict, errors.New("model replay request drift"))
		return
	}
	exchange := controller.tape.Exchanges[matched]
	if exchange.RejectionCode == "" {
		controller.bindReplayOperationLocked(identity.OperationKey, actualDigest, exchange.RequestOperation)
	}
	controller.consumed[matched] = true
	controller.next++
	controller.mu.Unlock()
	modelSpan := startModelTrace(controller.traceContext, controller.traceProvider, identity.Model, exchange.Sequence)
	defer finishModelTrace(modelSpan, exchange.ResponseStatus, nil)
	writeProxyResponse(writer, exchange.ResponseStatus, controller.denormalizeHeaders(exchange.ResponseHeaders, volatileBindings), controller.denormalizeResponse(exchange.ResponseBody, volatileBindings))
}

type modelRequestIdentity struct {
	Model           string
	Reasoning       string
	MaxOutputTokens int64
	OperationKey    string
	OperationKind   string
}

func (controller *modelTapeController) validateRequest(request *http.Request, body []byte) (modelRequestIdentity, error) {
	if request.Method != http.MethodPost || request.URL.RequestURI() != controller.expectedPath {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request endpoint does not match frozen protocol")
	}
	if !hasModelProxyCredential(request.Header, controller.proxyCredential) {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model proxy credential is invalid")
	}
	identity, err := parseModelRequestIdentity(body, controller.tape.Protocol)
	if err != nil {
		return modelRequestIdentity{}, err
	}
	if identity.Model != controller.tape.Model {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request does not match frozen model")
	}
	if identity.Reasoning != controller.tape.Reasoning {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request does not match frozen reasoning effort")
	}
	if identity.MaxOutputTokens < 1 || identity.MaxOutputTokens > int64(controller.tape.MaxOutputTokens) {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request exceeds frozen output token limit")
	}
	operationKeys := request.Header.Values("Idempotency-Key")
	if len(operationKeys) != 1 {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request operation identity is invalid")
	}
	identity.OperationKey = operationKeys[0]
	if identity.OperationKey != strings.TrimSpace(identity.OperationKey) || identity.OperationKey == "" || len(identity.OperationKey) > maxOperationKeyBytes {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request operation identity is invalid")
	}
	var classified bool
	identity.OperationKind, classified = modelOperationKind(identity.OperationKey)
	if controller.strictOperationKinds && !classified {
		return modelRequestIdentity{}, fmt.Errorf("evaluation Web model request operation kind is unclassified")
	}
	return identity, nil
}

// Web release evidence accepts only the Agent-owned operation namespaces
// below. Unknown keys remain usable for non-Web adapters, whose step evidence
// comes from their own sealed trajectory, but cannot silently become zero-step
// Enterprise observations.
func modelOperationKind(operationKey string) (string, bool) {
	if conversationStepOperation.MatchString(operationKey) || conversationReplyOperation.MatchString(operationKey) || taskStepOperation.MatchString(operationKey) {
		return modelOperationExecutionStep, true
	}
	if conversationPlanOperation.MatchString(operationKey) || conversationSummaryOperation.MatchString(operationKey) || conversationMemoryOperation.MatchString(operationKey) || memoryRankOperation.MatchString(operationKey) || taskMemoryOperation.MatchString(operationKey) {
		return modelOperationAuxiliary, true
	}
	return modelOperationAuxiliary, false
}

func validModelOperationKind(kind string) bool {
	return kind == modelOperationExecutionStep || kind == modelOperationAuxiliary
}

func modelProtocolEndpointPath(basePath, protocol string) (string, error) {
	suffixes := map[string]string{
		"chat_completions": "/chat/completions",
		"messages":         "/messages",
		"responses":        "/responses",
	}
	suffix, ok := suffixes[protocol]
	if !ok {
		return "", fmt.Errorf("evaluation model protocol is invalid")
	}
	return strings.TrimRight(basePath, "/") + suffix, nil
}

func parseModelRequestIdentity(body []byte, protocol string) (modelRequestIdentity, error) {
	fields, err := decodeJSONObject(body)
	if err != nil {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request is not a JSON object: %w", err)
	}
	model, err := decodeJSONStringField(fields, "model", true)
	if err != nil {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request model is invalid: %w", err)
	}
	var reasoning string
	switch protocol {
	case "chat_completions":
		reasoning, err = decodeJSONStringField(fields, "reasoning_effort", false)
	case "messages":
		reasoning, err = decodeNestedJSONStringField(fields, "output_config", "effort")
	case "responses":
		reasoning, err = decodeNestedJSONStringField(fields, "reasoning", "effort")
	default:
		return modelRequestIdentity{}, fmt.Errorf("evaluation model protocol is invalid")
	}
	if err != nil {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request reasoning effort is invalid: %w", err)
	}
	maxOutputTokens, err := decodeRequestMaxOutputTokens(fields, protocol)
	if err != nil {
		return modelRequestIdentity{}, fmt.Errorf("evaluation model request output token limit is invalid: %w", err)
	}
	return modelRequestIdentity{Model: model, Reasoning: reasoning, MaxOutputTokens: maxOutputTokens}, nil
}

func decodeRequestMaxOutputTokens(fields map[string]json.RawMessage, protocol string) (int64, error) {
	name := ""
	switch protocol {
	case "chat_completions":
		_, hasTokens := fields["max_tokens"]
		_, hasCompletionTokens := fields["max_completion_tokens"]
		if hasTokens == hasCompletionTokens {
			return 0, fmt.Errorf("exactly one of max_tokens or max_completion_tokens is required")
		}
		if hasTokens {
			name = "max_tokens"
		} else {
			name = "max_completion_tokens"
		}
	case "messages":
		name = "max_tokens"
	case "responses":
		name = "max_output_tokens"
	default:
		return 0, fmt.Errorf("evaluation model protocol is invalid")
	}
	return decodeJSONPositiveIntegerField(fields, name)
}

func decodeJSONObject(raw []byte) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return nil, fmt.Errorf("expected object")
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		token, tokenErr := decoder.Token()
		if tokenErr != nil {
			return nil, tokenErr
		}
		name, ok := token.(string)
		if !ok {
			return nil, fmt.Errorf("object field name is invalid")
		}
		if _, duplicate := fields[name]; duplicate {
			return nil, fmt.Errorf("duplicate object field %q", name)
		}
		var value json.RawMessage
		if err = decoder.Decode(&value); err != nil {
			return nil, err
		}
		fields[name] = value
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') {
		return nil, fmt.Errorf("object is incomplete")
	}
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("JSON document has trailing content")
	}
	return fields, nil
}

func decodeJSONStringField(fields map[string]json.RawMessage, name string, required bool) (string, error) {
	raw, ok := fields[name]
	if !ok {
		if required {
			return "", fmt.Errorf("field %q is required", name)
		}
		return "", nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("field %q must be a string", name)
	}
	return value, nil
}

func decodeJSONPositiveIntegerField(fields map[string]json.RawMessage, name string) (int64, error) {
	raw, ok := fields[name]
	if !ok {
		return 0, fmt.Errorf("field %q is required", name)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return 0, fmt.Errorf("field %q must be a positive integer", name)
	}
	number, ok := decoded.(json.Number)
	if !ok {
		return 0, fmt.Errorf("field %q must be a positive integer", name)
	}
	value, err := number.Int64()
	if err != nil || value < 1 {
		return 0, fmt.Errorf("field %q must be a positive integer", name)
	}
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return 0, fmt.Errorf("field %q has trailing content", name)
	}
	return value, nil
}

func decodeNestedJSONStringField(fields map[string]json.RawMessage, objectName, fieldName string) (string, error) {
	raw, ok := fields[objectName]
	if !ok {
		return "", nil
	}
	nested, err := decodeJSONObject(raw)
	if err != nil {
		return "", fmt.Errorf("field %q is invalid: %w", objectName, err)
	}
	return decodeJSONStringField(nested, fieldName, false)
}

func (controller *modelTapeController) reserveSequence(operationKey, requestSHA256 string) (int, int, int, error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.next >= controller.tape.MaxModelCalls {
		return 0, 0, 0, errModelCallLimit
	}
	requestOperation, exists := controller.recordOperationByKey[operationKey]
	if exists {
		if controller.recordSHAByKey[operationKey] != requestSHA256 {
			sequence, group := controller.reserveRejectedSequenceLocked()
			return sequence, group, requestOperation, errModelOperationConflict
		}
	} else {
		for operation, active := range controller.activeOperations {
			if active > 0 && controller.recordSHAByOperation[operation] == requestSHA256 {
				sequence, group := controller.reserveRejectedSequenceLocked()
				return sequence, group, operation, errModelConcurrentIdentity
			}
		}
		requestOperation = len(controller.recordOperationByKey) + 1
		controller.recordOperationByKey[operationKey] = requestOperation
		controller.recordSHAByKey[operationKey] = requestSHA256
		controller.recordSHAByOperation[requestOperation] = requestSHA256
	}
	if controller.inFlight == 0 {
		controller.recordGroup++
	}
	controller.next++
	controller.inFlight++
	controller.activeOperations[requestOperation]++
	return controller.next, controller.recordGroup, requestOperation, nil
}

func (controller *modelTapeController) reserveRejectedSequenceLocked() (int, int) {
	if controller.inFlight == 0 {
		controller.recordGroup++
	}
	controller.next++
	return controller.next, controller.recordGroup
}

func (controller *modelTapeController) replayOperationCompatibleLocked(operationKey, requestSHA256 string, exchange modelTapeExchange) bool {
	requestOperation := exchange.RequestOperation
	switch exchange.RejectionCode {
	case modelRejectionOperationConflict:
		operation, exists := controller.replayOperationByKey[operationKey]
		return exists && operation == requestOperation && controller.replaySHAByKey[operationKey] != requestSHA256
	case modelRejectionConcurrentIdentity:
		if _, exists := controller.replayOperationByKey[operationKey]; exists {
			return false
		}
		boundKey, exists := controller.replayKeyByOperation[requestOperation]
		return exists && controller.replaySHAByKey[boundKey] == requestSHA256
	case "":
	default:
		return false
	}
	if operation, exists := controller.replayOperationByKey[operationKey]; exists {
		return operation == requestOperation && controller.replaySHAByKey[operationKey] == requestSHA256
	}
	_, bound := controller.replayKeyByOperation[requestOperation]
	return !bound
}

func (controller *modelTapeController) bindReplayOperationLocked(operationKey, requestSHA256 string, requestOperation int) {
	if _, exists := controller.replayOperationByKey[operationKey]; exists {
		return
	}
	controller.replayOperationByKey[operationKey] = requestOperation
	controller.replayKeyByOperation[requestOperation] = operationKey
	controller.replaySHAByKey[operationKey] = requestSHA256
}

func (controller *modelTapeController) finishRequest(requestOperation int) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.inFlight < 1 || controller.activeOperations[requestOperation] < 1 {
		controller.firstErrorLocked(fmt.Errorf("evaluation model request concurrency state is invalid"))
		return
	}
	controller.inFlight--
	controller.activeOperations[requestOperation]--
}

func (controller *modelTapeController) addExchange(exchange modelTapeExchange) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.tape.Exchanges = append(controller.tape.Exchanges, exchange)
}

func (controller *modelTapeController) setError(err error) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	controller.firstErrorLocked(err)
}

func (controller *modelTapeController) firstErrorLocked(err error) {
	if controller.firstErr == nil {
		controller.firstErr = err
	}
}

func (controller *modelTapeController) fail(writer http.ResponseWriter, status int, err error) {
	controller.setError(err)
	writeProxyResponse(writer, status, map[string][]string{"Content-Type": {"application/json"}}, []byte(`{"error":{"type":"evaluation_model_tape_failure"}}`))
}

func (controller *modelTapeController) AssertConsumed() error {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.firstErr != nil {
		return controller.firstErr
	}
	if controller.mode == ModelModeReplay && controller.next != len(controller.tape.Exchanges) {
		return fmt.Errorf("evaluation model replay consumed %d of %d exchanges", controller.next, len(controller.tape.Exchanges))
	}
	return nil
}

func (controller *modelTapeController) Write(path string, input modelTapeTimingInput) (string, int, modelTapeTiming, error) {
	controller.mu.Lock()
	timing, timingErr := controller.finalizeTimingLocked(input)
	tape := controller.tape
	firstErr := controller.firstErr
	controller.mu.Unlock()
	if firstErr != nil {
		return "", 0, modelTapeTiming{}, firstErr
	}
	if timingErr != nil {
		return "", 0, modelTapeTiming{}, timingErr
	}
	sort.Slice(tape.Exchanges, func(i, j int) bool { return tape.Exchanges[i].Sequence < tape.Exchanges[j].Sequence })
	previousGroup := 0
	requestSHAByOperation := map[int]string{}
	operationByConcurrentRequest := map[string]int{}
	maxOperation := 0
	for index, exchange := range tape.Exchanges {
		if exchange.Sequence != index+1 || !validNextConcurrencyGroup(previousGroup, exchange.ConcurrencyGroup) || !validRequestOperation(requestSHAByOperation, &maxOperation, exchange, tape.MaxModelCalls) || !validConcurrentOperation(operationByConcurrentRequest, exchange) || !validModelOperationKind(exchange.RequestKind) || !validModelRejection(exchange) || !validModelWait(exchange) || !sha256Text.MatchString(exchange.RequestSHA256) || !sha256Text.MatchString(exchange.ResponseSHA256) {
			return "", 0, modelTapeTiming{}, fmt.Errorf("evaluation model tape exchange sequence is invalid")
		}
		previousGroup = exchange.ConcurrencyGroup
	}
	sealed, err := sealModelTape(tape)
	if err != nil {
		return "", 0, modelTapeTiming{}, err
	}
	raw, err := json.MarshalIndent(sealed, "", "  ")
	if err != nil {
		return "", 0, modelTapeTiming{}, err
	}
	raw = append(raw, '\n')
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, modelTapeTiming{}, err
	}
	if _, err = file.Write(raw); err != nil {
		_ = file.Close()
		return "", 0, modelTapeTiming{}, err
	}
	if err = file.Close(); err != nil {
		return "", 0, modelTapeTiming{}, err
	}
	digest, err := FileSHA256(path)
	return digest, len(sealed.Exchanges), timing, err
}

func (controller *modelTapeController) finalizeTimingLocked(input modelTapeTimingInput) (modelTapeTiming, error) {
	if controller.mode == ModelModeRecord {
		taskDurationMillis := input.TaskDurationMicros / int64(time.Millisecond/time.Microsecond)
		modelWaitMillis, err := modelWaitMillis(controller.tape.Exchanges, input.TaskStartOffsetMicros, input.TaskDurationMicros)
		if err != nil || input.AttemptDurationMillis < 0 || input.TaskStartOffsetMicros < 0 || input.TaskDurationMicros < 0 || taskDurationMillis > input.AttemptDurationMillis || modelWaitMillis > taskDurationMillis {
			return modelTapeTiming{}, fmt.Errorf("evaluation model tape timing is invalid")
		}
		controller.tape.AttemptDurationMillis = input.AttemptDurationMillis
		controller.tape.TaskStartOffsetMicros = input.TaskStartOffsetMicros
		controller.tape.TaskDurationMicros = input.TaskDurationMicros
		controller.tape.TaskDurationMillis = taskDurationMillis
		controller.tape.ModelWaitMillis = modelWaitMillis
		controller.tape.HarnessDurationMillis = taskDurationMillis - modelWaitMillis
		controller.tape.OrchestrationDurationMillis = input.AttemptDurationMillis - taskDurationMillis
	}
	timing := modelTapeTiming{
		AttemptDurationMillis:       controller.tape.AttemptDurationMillis,
		TaskDurationMillis:          controller.tape.TaskDurationMillis,
		ModelWaitMillis:             controller.tape.ModelWaitMillis,
		HarnessDurationMillis:       controller.tape.HarnessDurationMillis,
		OrchestrationDurationMillis: controller.tape.OrchestrationDurationMillis,
	}
	if !validModelTapeTiming(controller.tape) {
		return modelTapeTiming{}, fmt.Errorf("evaluation model tape timing is invalid")
	}
	return timing, nil
}

func modelWaitMillis(exchanges []modelTapeExchange, taskStartMicros, taskDurationMicros int64) (int64, error) {
	type interval struct{ start, end int64 }
	intervals := make([]interval, 0, len(exchanges))
	if taskStartMicros < 0 || taskDurationMicros < 0 || taskStartMicros > math.MaxInt64-taskDurationMicros {
		return 0, fmt.Errorf("evaluation task timing window is invalid")
	}
	taskEndMicros := taskStartMicros + taskDurationMicros
	for _, exchange := range exchanges {
		if !validModelWait(exchange) {
			return 0, fmt.Errorf("evaluation model wait interval is invalid")
		}
		if exchange.RejectionCode != "" {
			continue
		}
		if exchange.ModelWaitStartMicros > math.MaxInt64-exchange.ModelWaitDurationMicros {
			return 0, fmt.Errorf("evaluation model wait interval exceeds the supported range")
		}
		end := exchange.ModelWaitStartMicros + exchange.ModelWaitDurationMicros
		if exchange.ModelWaitStartMicros < taskStartMicros || end > taskEndMicros {
			return 0, fmt.Errorf("evaluation model wait interval is outside the task timing window")
		}
		if exchange.ModelWaitDurationMicros == 0 {
			continue
		}
		intervals = append(intervals, interval{start: exchange.ModelWaitStartMicros, end: end})
	}
	sort.Slice(intervals, func(i, j int) bool {
		if intervals[i].start == intervals[j].start {
			return intervals[i].end < intervals[j].end
		}
		return intervals[i].start < intervals[j].start
	})
	var total, start, end int64
	for index, current := range intervals {
		if index == 0 {
			start, end = current.start, current.end
			continue
		}
		if current.start <= end {
			if current.end > end {
				end = current.end
			}
			continue
		}
		if end-start > math.MaxInt64-total {
			return 0, fmt.Errorf("evaluation model wait duration exceeds the supported range")
		}
		total += end - start
		start, end = current.start, current.end
	}
	if len(intervals) != 0 {
		if end-start > math.MaxInt64-total {
			return 0, fmt.Errorf("evaluation model wait duration exceeds the supported range")
		}
		total += end - start
	}
	return total / int64(time.Millisecond/time.Microsecond), nil
}

func validModelTapeTiming(tape modelTape) bool {
	if tape.AttemptDurationMillis < 0 || tape.TaskStartOffsetMicros < 0 || tape.TaskDurationMicros < 0 || tape.TaskDurationMillis != tape.TaskDurationMicros/int64(time.Millisecond/time.Microsecond) || tape.TaskDurationMillis > tape.AttemptDurationMillis || tape.ModelWaitMillis < 0 || tape.HarnessDurationMillis < 0 || tape.ModelWaitMillis > tape.TaskDurationMillis || tape.OrchestrationDurationMillis != tape.AttemptDurationMillis-tape.TaskDurationMillis {
		return false
	}
	observed, err := modelWaitMillis(tape.Exchanges, tape.TaskStartOffsetMicros, tape.TaskDurationMicros)
	return err == nil && observed == tape.ModelWaitMillis && tape.HarnessDurationMillis == tape.TaskDurationMillis-tape.ModelWaitMillis
}

func validModelWait(exchange modelTapeExchange) bool {
	if exchange.ModelWaitStartMicros < 0 || exchange.ModelWaitDurationMicros < 0 {
		return false
	}
	if exchange.RejectionCode != "" {
		return exchange.ModelWaitStartMicros == 0 && exchange.ModelWaitDurationMicros == 0
	}
	return true
}

func (controller *modelTapeController) FailureResults(specs []FailureInjectionSpec) []FailureInjectionResult {
	controller.mu.Lock()
	exchanges := append([]modelTapeExchange(nil), controller.tape.Exchanges...)
	controller.mu.Unlock()
	return failureResultsFromExchanges(exchanges, specs)
}

// ObservedUsage derives billable model usage from evaluator-owned response
// traffic. Agent-reported counters are not release evidence: every outbound
// attempt is counted, while tokens come only from successful provider usage
// envelopes recorded in the sealed tape.
func (controller *modelTapeController) ObservedUsage() (Usage, error) {
	controller.mu.Lock()
	exchanges := append([]modelTapeExchange(nil), controller.tape.Exchanges...)
	protocol := controller.tape.Protocol
	controller.mu.Unlock()
	usage := Usage{ModelCalls: len(exchanges)}
	operations := map[int]bool{}
	stepOperations := map[int]bool{}
	for _, exchange := range exchanges {
		operations[exchange.RequestOperation] = true
		if exchange.RequestKind == modelOperationExecutionStep {
			stepOperations[exchange.RequestOperation] = true
		}
		if exchange.ResponseStatus < 200 || exchange.ResponseStatus >= 300 {
			continue
		}
		responseBody, err := decodedModelResponseBody(exchange.ResponseBody, exchange.ResponseHeaders)
		if err != nil {
			return Usage{}, fmt.Errorf("evaluation model response %d encoding is invalid: %w", exchange.Sequence, err)
		}
		observed, err := modelResponseUsage(responseBody, protocol)
		if err != nil {
			return Usage{}, fmt.Errorf("evaluation model response %d usage is invalid: %w", exchange.Sequence, err)
		}
		usage.ModelToolCalls += observed.ModelToolCalls
		usage.InputTokens += observed.InputTokens
		usage.OutputTokens += observed.OutputTokens
		usage.CacheReadTokens += observed.CacheReadTokens
		usage.CacheWriteTokens += observed.CacheWriteTokens
	}
	usage.Steps = len(stepOperations)
	usage.ModelOperations = len(operations)
	return usage, nil
}

func decodedModelResponseBody(raw []byte, headers map[string][]string) ([]byte, error) {
	encodings := []string{}
	for name, values := range headers {
		if !strings.EqualFold(name, "Content-Encoding") {
			continue
		}
		for _, value := range values {
			for _, encoding := range strings.Split(value, ",") {
				if trimmed := strings.TrimSpace(strings.ToLower(encoding)); trimmed != "" {
					encodings = append(encodings, trimmed)
				}
			}
		}
	}
	if len(encodings) == 0 {
		return raw, nil
	}
	if len(encodings) != 1 || encodings[0] != "gzip" {
		return nil, fmt.Errorf("unsupported provider content encoding %q", strings.Join(encodings, ", "))
	}
	reader, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("open provider gzip response: %w", err)
	}
	decoded, readErr := io.ReadAll(io.LimitReader(reader, maxModelTapeBody+1))
	closeErr := reader.Close()
	if readErr != nil {
		return nil, fmt.Errorf("decode provider gzip response: %w", readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close provider gzip response: %w", closeErr)
	}
	if len(decoded) > maxModelTapeBody {
		return nil, fmt.Errorf("decoded evaluation model traffic exceeds %d bytes", maxModelTapeBody)
	}
	return decoded, nil
}

// decodedModelResponseHeaders matches decodedModelResponseBody: replay serves
// the canonical decoded bytes, so retaining Content-Encoding would make the
// client try to decompress bytes that are no longer compressed.
func decodedModelResponseHeaders(headers map[string][]string) map[string][]string {
	out := make(map[string][]string, len(headers))
	for name, values := range headers {
		if strings.EqualFold(name, "Content-Encoding") {
			continue
		}
		out[name] = append([]string(nil), values...)
	}
	return out
}

func modelResponseUsage(raw []byte, protocol string) (Usage, error) {
	frames, err := modelResponseFrames(raw)
	if err != nil {
		return Usage{}, err
	}
	usage := map[string]any{}
	for _, frame := range frames {
		mergeModelUsage(usage, frame["usage"])
		if message, ok := frame["message"].(map[string]any); ok {
			mergeModelUsage(usage, message["usage"])
		}
		if response, ok := frame["response"].(map[string]any); ok {
			mergeModelUsage(usage, response["usage"])
		}
	}
	if len(usage) == 0 {
		return Usage{}, errors.New("provider usage is missing")
	}
	inputKeys, outputKeys := []string{"input_tokens", "prompt_tokens"}, []string{"output_tokens", "completion_tokens"}
	input, inputOK := nonnegativeJSONInteger(usage, inputKeys...)
	output, outputOK := nonnegativeJSONInteger(usage, outputKeys...)
	if !inputOK || !outputOK {
		return Usage{}, errors.New("provider token usage is missing")
	}
	cacheRead, cacheReadDeclared, cacheReadOK := consistentNonnegativeJSONInteger(usage, "cache_read_input_tokens", "cache_read_tokens")
	cacheWrite, _, cacheWriteOK := consistentNonnegativeJSONInteger(usage, "cache_creation_input_tokens", "cache_write_tokens")
	if !cacheReadOK || !cacheWriteOK {
		return Usage{}, errors.New("provider cache token usage is invalid")
	}
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details"} {
		rawDetails, declared := usage[key]
		if !declared {
			continue
		}
		details, validDetails := rawDetails.(map[string]any)
		if !validDetails {
			return Usage{}, errors.New("provider cache token usage is invalid")
		}
		value, valueDeclared, valid := consistentNonnegativeJSONInteger(details, "cached_tokens")
		if !valid || valueDeclared && cacheReadDeclared && value != cacheRead {
			return Usage{}, errors.New("provider cache token usage is inconsistent")
		}
		if valueDeclared {
			cacheRead, cacheReadDeclared = value, true
		}
	}
	deepSeekHit, deepSeekHitDeclared, deepSeekHitOK := consistentNonnegativeJSONInteger(usage, "prompt_cache_hit_tokens")
	deepSeekMiss, deepSeekMissDeclared, deepSeekMissOK := consistentNonnegativeJSONInteger(usage, "prompt_cache_miss_tokens")
	if deepSeekHitDeclared || deepSeekMissDeclared {
		if !deepSeekHitOK || !deepSeekMissOK || !deepSeekHitDeclared || !deepSeekMissDeclared || deepSeekHit > input || deepSeekMiss != input-deepSeekHit || cacheReadDeclared && cacheRead != deepSeekHit {
			return Usage{}, errors.New("provider cache token usage is inconsistent")
		}
		cacheRead, cacheReadDeclared = deepSeekHit, true
	}
	// Native Messages usage reports fresh input separately from cache reads and
	// writes. Normalize InputTokens to the same total-input basis used by the
	// headless adapter and release cost gate. Gateway/OpenAI prompt_tokens is
	// already the total and must not be expanded again.
	if protocol == "messages" {
		if _, promptTotal := usage["prompt_tokens"]; !promptTotal {
			if cacheRead > math.MaxInt64-cacheWrite || input > math.MaxInt64-cacheRead-cacheWrite {
				return Usage{}, errors.New("provider token usage exceeds the supported range")
			}
			input += cacheRead + cacheWrite
		}
	}
	if cacheWrite > input || cacheRead > input-cacheWrite {
		return Usage{}, errors.New("provider cache token usage exceeds total input")
	}
	toolCalls, err := modelResponseToolCalls(frames, protocol)
	if err != nil {
		return Usage{}, err
	}
	return Usage{ModelToolCalls: toolCalls, InputTokens: input, OutputTokens: output, CacheReadTokens: cacheRead, CacheWriteTokens: cacheWrite}, nil
}

func modelResponseFrames(raw []byte) ([]map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("provider response is empty")
	}
	if trimmed[0] == '{' {
		frame, err := decodeModelResponseFrame(trimmed)
		if err != nil {
			return nil, err
		}
		return []map[string]any{frame}, nil
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), maxModelTapeBody+1)
	frames := []map[string]any{}
	var data strings.Builder
	flush := func() error {
		if data.Len() == 0 {
			return nil
		}
		value := strings.TrimSuffix(data.String(), "\n")
		data.Reset()
		if value == "[DONE]" {
			return nil
		}
		frame, err := decodeModelResponseFrame([]byte(value))
		if err != nil {
			return err
		}
		frames = append(frames, frame)
		return nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return nil, err
			}
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		if field == "data" {
			data.WriteString(strings.TrimPrefix(value, " "))
			data.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if data.Len() != 0 {
		return nil, errors.New("provider SSE response is unterminated")
	}
	if len(frames) == 0 {
		return nil, errors.New("provider SSE response has no JSON frames")
	}
	return frames, nil
}

func decodeModelResponseFrame(raw []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var frame map[string]any
	if err := decoder.Decode(&frame); err != nil || frame == nil {
		return nil, errors.New("provider response frame is invalid")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("provider response frame has trailing JSON")
	}
	return frame, nil
}

func mergeModelUsage(target map[string]any, source any) {
	values, ok := source.(map[string]any)
	if !ok {
		return
	}
	for key, value := range values {
		target[key] = value
	}
}

func modelResponseToolCalls(frames []map[string]any, protocol string) (int, error) {
	calls := map[string]bool{}
	for frameIndex, frame := range frames {
		switch protocol {
		case "chat_completions":
			for choiceIndex, value := range modelArray(frame["choices"]) {
				choice, _ := value.(map[string]any)
				for _, field := range []string{"delta", "message"} {
					message, _ := choice[field].(map[string]any)
					for callIndex, callValue := range modelArray(message["tool_calls"]) {
						call, _ := callValue.(map[string]any)
						index := modelInteger(call["index"], callIndex)
						calls[fmt.Sprintf("chat:%d:%d", choiceIndex, index)] = true
					}
					if value, found := message["function_call"]; found && value != nil {
						calls[fmt.Sprintf("chat-legacy:%d", choiceIndex)] = true
					}
				}
			}
		case "messages":
			modelMessageToolBlocks(calls, modelArray(frame["content"]), fmt.Sprintf("messages:%d", frameIndex))
			if message, ok := frame["message"].(map[string]any); ok {
				modelMessageToolBlocks(calls, modelArray(message["content"]), fmt.Sprintf("messages:%d:message", frameIndex))
			}
			if block, ok := frame["content_block"].(map[string]any); ok {
				modelMessageToolBlock(calls, block, fmt.Sprintf("messages:block:%d", modelInteger(frame["index"], frameIndex)))
			}
		case "responses":
			modelResponseOutputCalls(calls, modelArray(frame["output"]), fmt.Sprintf("responses:%d", frameIndex))
			if response, ok := frame["response"].(map[string]any); ok {
				modelResponseOutputCalls(calls, modelArray(response["output"]), fmt.Sprintf("responses:%d:response", frameIndex))
			}
			if item, ok := frame["item"].(map[string]any); ok {
				modelResponseOutputCall(calls, item, fmt.Sprintf("responses:item:%d", frameIndex))
			}
		default:
			return 0, errors.New("provider protocol is unsupported")
		}
	}
	return len(calls), nil
}

func modelMessageToolBlocks(calls map[string]bool, blocks []any, prefix string) {
	for index, value := range blocks {
		block, _ := value.(map[string]any)
		modelMessageToolBlock(calls, block, fmt.Sprintf("%s:%d", prefix, index))
	}
}

func modelMessageToolBlock(calls map[string]bool, block map[string]any, fallback string) {
	if block["type"] != "tool_use" {
		return
	}
	calls[modelCallIdentity(block, fallback)] = true
}

func modelResponseOutputCalls(calls map[string]bool, output []any, prefix string) {
	for index, value := range output {
		item, _ := value.(map[string]any)
		modelResponseOutputCall(calls, item, fmt.Sprintf("%s:%d", prefix, index))
	}
}

func modelResponseOutputCall(calls map[string]bool, item map[string]any, fallback string) {
	if item["type"] != "function_call" {
		return
	}
	calls[modelCallIdentity(item, fallback)] = true
}

func modelCallIdentity(value map[string]any, fallback string) string {
	for _, key := range []string{"call_id", "id"} {
		if text, ok := value[key].(string); ok && text != "" {
			return text
		}
	}
	return fallback
}

func modelArray(value any) []any {
	items, _ := value.([]any)
	return items
}

func modelInteger(value any, fallback int) int {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Int64()
		if err == nil && parsed >= 0 && parsed <= 1_000_000 {
			return int(parsed)
		}
	case float64:
		if typed >= 0 && typed <= 1_000_000 && typed == float64(int(typed)) {
			return int(typed)
		}
	}
	return fallback
}

func nonnegativeJSONInteger(values map[string]any, keys ...string) (int64, bool) {
	for _, key := range keys {
		value, exists := values[key]
		if !exists {
			continue
		}
		switch typed := value.(type) {
		case json.Number:
			parsed, err := typed.Int64()
			return parsed, err == nil && parsed >= 0
		case float64:
			parsed := int64(typed)
			return parsed, typed >= 0 && typed == float64(parsed)
		}
		return 0, false
	}
	return 0, false
}

func consistentNonnegativeJSONInteger(values map[string]any, keys ...string) (int64, bool, bool) {
	var value int64
	var declared bool
	for _, key := range keys {
		if _, exists := values[key]; !exists {
			continue
		}
		current, valid := nonnegativeJSONInteger(values, key)
		if !valid || declared && current != value {
			return 0, true, false
		}
		value, declared = current, true
	}
	return value, declared, true
}

func failureResultsFromExchanges(exchanges []modelTapeExchange, specs []FailureInjectionSpec) []FailureInjectionResult {
	results := make([]FailureInjectionResult, 0, len(specs))
	for _, spec := range specs {
		result := FailureInjectionResult{ID: spec.ID}
		for index, exchange := range exchanges {
			if exchange.InjectedFailureID == spec.ID {
				result.Injected = true
				for _, later := range exchanges[index+1:] {
					if later.RequestOperation == exchange.RequestOperation && later.ResponseStatus >= 200 && later.ResponseStatus < 300 {
						result.Recovered = true
						break
					}
				}
				break
			}
		}
		results = append(results, result)
	}
	sort.Slice(results, func(i, j int) bool { return results[i].ID < results[j].ID })
	return results
}

func validateModelTape(tape modelTape, suite Suite, item CaseSpec, agent AgentSpec, repetition int) error {
	suiteSHA256, err := SuiteSHA256(suite)
	expectedPath, pathErr := modelProtocolEndpointPathFromURL(suite.Model.BaseURL, suite.Model.Protocol)
	if err != nil || pathErr != nil || tape.Schema != modelTapeSchema || tape.Version != modelTapeVersion || !sha256Text.MatchString(tape.DatasetSHA256) || tape.DatasetSHA256 != suite.DatasetSHA256 || !sha256Text.MatchString(tape.MethodSHA256) || tape.MethodSHA256 != suite.MethodSHA256 || !sha256Text.MatchString(tape.SuiteSHA256) || tape.SuiteSHA256 != suiteSHA256 || tape.CaseID != item.ID || tape.AgentID != agent.ID || tape.Repetition != repetition || tape.Model != suite.Model.Model || tape.ModelFingerprint != suite.Model.Fingerprint || tape.Reasoning != suite.Model.Reasoning || tape.Protocol != suite.Model.Protocol || tape.MaxModelCalls != suite.Budget.MaxModelCalls || tape.MaxOutputTokens != suite.Model.OutputTokens || len(tape.Exchanges) > tape.MaxModelCalls || !validModelTapeTiming(tape) {
		return fmt.Errorf("evaluation model tape identity is invalid")
	}
	sealed, err := sealModelTape(tape)
	if err != nil || sealed.EvidenceSHA256 != tape.EvidenceSHA256 {
		return fmt.Errorf("evaluation model tape evidence is invalid")
	}
	requestSHAByOperation := map[int]string{}
	operationByConcurrentRequest := map[string]int{}
	maxOperation := 0
	for index, exchange := range tape.Exchanges {
		previousGroup := 0
		if index > 0 {
			previousGroup = tape.Exchanges[index-1].ConcurrencyGroup
		}
		if exchange.Sequence != index+1 || !validNextConcurrencyGroup(previousGroup, exchange.ConcurrencyGroup) || !validRequestOperation(requestSHAByOperation, &maxOperation, exchange, tape.MaxModelCalls) || !validConcurrentOperation(operationByConcurrentRequest, exchange) || !validModelOperationKind(exchange.RequestKind) || !validModelRejection(exchange) || !validModelWait(exchange) || exchange.Method != http.MethodPost || exchange.Path != expectedPath || exchange.RequestModel != suite.Model.Model || exchange.RequestReasoning != suite.Model.Reasoning || exchange.RequestMaxOutput < 1 || exchange.RequestMaxOutput > int64(suite.Model.OutputTokens) || exchange.ResponseStatus < 100 || exchange.ResponseStatus > 599 || !sha256Text.MatchString(exchange.RequestSHA256) || digestBytes(exchange.ResponseBody) != exchange.ResponseSHA256 {
			return fmt.Errorf("evaluation model tape exchange %d is invalid", index+1)
		}
	}
	return nil
}

func validRequestOperation(requestSHAByOperation map[int]string, maxOperation *int, exchange modelTapeExchange, limit int) bool {
	operation, requestSHA256 := exchange.RequestOperation, exchange.RequestSHA256
	if operation < 1 || operation > limit {
		return false
	}
	if prior, exists := requestSHAByOperation[operation]; exists {
		if exchange.RejectionCode == modelRejectionOperationConflict {
			return prior != requestSHA256
		}
		return prior == requestSHA256
	}
	if exchange.RejectionCode == modelRejectionOperationConflict || exchange.RejectionCode == modelRejectionConcurrentIdentity {
		return false
	}
	if operation != *maxOperation+1 {
		return false
	}
	requestSHAByOperation[operation] = requestSHA256
	*maxOperation = operation
	return true
}

func validModelRejection(exchange modelTapeExchange) bool {
	switch exchange.RejectionCode {
	case "":
		return true
	case modelRejectionOperationConflict, modelRejectionConcurrentIdentity:
		return exchange.ResponseStatus == http.StatusConflict && exchange.InjectedFailureID == ""
	default:
		return false
	}
}

func validConcurrentOperation(operationByRequest map[string]int, exchange modelTapeExchange) bool {
	key := strconv.Itoa(exchange.ConcurrencyGroup) + "\x00" + exchange.RequestSHA256
	if operation, exists := operationByRequest[key]; exists {
		return operation == exchange.RequestOperation
	}
	operationByRequest[key] = exchange.RequestOperation
	return true
}

func validNextConcurrencyGroup(previous, current int) bool {
	if previous == 0 {
		return current == 1
	}
	return current == previous || current == previous+1
}

func modelProtocolEndpointPathFromURL(raw, protocol string) (string, error) {
	endpoint, err := parseTapeEndpoint(raw)
	if err != nil {
		return "", err
	}
	return modelProtocolEndpointPath(endpoint.EscapedPath(), protocol)
}

func sealModelTape(tape modelTape) (modelTape, error) {
	tape.EvidenceSHA256 = ""
	digest, err := hashJSON(tape)
	if err != nil {
		return tape, err
	}
	tape.EvidenceSHA256 = digest
	return tape, nil
}

func decodeStrictJSONFile(path string, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("JSON document has trailing content")
	}
	return nil
}

func readBoundedBody(body io.ReadCloser) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, maxModelTapeBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxModelTapeBody {
		return nil, fmt.Errorf("evaluation model traffic exceeds %d bytes", maxModelTapeBody)
	}
	return raw, nil
}

func safeResponseHeaders(headers http.Header) map[string][]string {
	out := map[string][]string{}
	for name, values := range headers {
		canonical := http.CanonicalHeaderKey(name)
		lower := strings.ToLower(canonical)
		if strings.EqualFold(canonical, failureHeader) || isHopHeader(canonical) || strings.Contains(lower, "authorization") || strings.Contains(lower, "cookie") || strings.Contains(lower, "token") || strings.Contains(lower, "secret") || strings.Contains(lower, "api-key") {
			continue
		}
		out[canonical] = append([]string(nil), values...)
	}
	return out
}

func writeProxyResponse(writer http.ResponseWriter, status int, headers map[string][]string, body []byte) {
	for name, values := range headers {
		if isHopHeader(name) || strings.EqualFold(name, failureHeader) || strings.EqualFold(name, "Content-Length") {
			continue
		}
		for _, value := range values {
			writer.Header().Add(name, value)
		}
	}
	writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	writer.WriteHeader(status)
	_, _ = writer.Write(body)
}

func isHopHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade":
		return true
	default:
		return false
	}
}

func (controller *modelTapeController) normalizeBase(value []byte) []byte {
	out := replaceTapePaths(value, [][2]string{{controller.workspace, workspaceMarker}, {controller.runRoot, runRootMarker}}, true)
	return controller.redactCredentials(out)
}

func (controller *modelTapeController) normalizeRequest(value []byte) ([]byte, modelTapeVolatileBindings, error) {
	return normalizeModelTapeRequest(controller.normalizeBase(value))
}

func (controller *modelTapeController) normalizeResponse(value []byte, bindings modelTapeVolatileBindings) []byte {
	return bindings.normalizeKnown(controller.normalizeBase(value))
}

func (controller *modelTapeController) normalizeResponseBody(value []byte, bindings modelTapeVolatileBindings) ([]byte, error) {
	normalized := controller.normalizeResponse(value, bindings)
	if controller.tape.Protocol != "chat_completions" || !bytes.Contains(normalized, []byte("data:")) {
		return normalized, nil
	}
	return normalizeChatCompletionSSE(normalized, bindings)
}

func (controller *modelTapeController) redactCredentials(value []byte) []byte {
	out := append([]byte(nil), value...)
	for _, credential := range []string{controller.credential, controller.proxyCredential} {
		if credential != "" {
			out = bytes.ReplaceAll(out, []byte(credential), []byte("${DOMAINRY_EVALUATION_REDACTED_CREDENTIAL}"))
		}
	}
	return out
}

func (controller *modelTapeController) denormalizeBase(value []byte) []byte {
	return replaceTapePaths(value, [][2]string{{workspaceMarker, controller.workspace}, {runRootMarker, controller.runRoot}}, false)
}

func (controller *modelTapeController) denormalizeResponse(value []byte, bindings modelTapeVolatileBindings) []byte {
	return controller.denormalizeBase(bindings.denormalize(value))
}

func (controller *modelTapeController) normalizeHeaders(headers map[string][]string, bindings modelTapeVolatileBindings) map[string][]string {
	return mapHeaderValues(headers, func(value []byte) []byte { return controller.normalizeResponse(value, bindings) })
}

func (controller *modelTapeController) denormalizeHeaders(headers map[string][]string, bindings modelTapeVolatileBindings) map[string][]string {
	return mapHeaderValues(headers, func(value []byte) []byte { return controller.denormalizeResponse(value, bindings) })
}

func mapHeaderValues(headers map[string][]string, transform func([]byte) []byte) map[string][]string {
	out := make(map[string][]string, len(headers))
	for name, values := range headers {
		mapped := make([]string, len(values))
		for index, value := range values {
			mapped[index] = string(transform([]byte(value)))
		}
		out[name] = mapped
	}
	return out
}

func replaceTapePaths(value []byte, replacements [][2]string, normalize bool) []byte {
	sort.Slice(replacements, func(i, j int) bool { return len(replacements[i][0]) > len(replacements[j][0]) })
	out := append([]byte(nil), value...)
	for _, replacement := range replacements {
		from, to := replacement[0], replacement[1]
		if from == "" {
			continue
		}
		if normalize {
			escaped := strings.Trim(strconv.Quote(from), `"`)
			out = bytes.ReplaceAll(out, []byte(escaped), []byte(to))
			out = bytes.ReplaceAll(out, []byte(from), []byte(to))
			continue
		}
		escaped := strings.Trim(strconv.Quote(to), `"`)
		out = bytes.ReplaceAll(out, []byte(from), []byte(escaped))
	}
	return out
}

func digestBytes(value []byte) string {
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}
