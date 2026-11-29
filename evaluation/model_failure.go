package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
)

// modelFailureController injects failures outside the Agent process. The
// benchmark, rather than the system under test, is therefore the authority for
// whether a failure happened and whether a later successful attempt of the
// same model operation recovered the provider path.
type modelFailureController struct {
	mu                 sync.Mutex
	server             *httptest.Server
	basePath           string
	requests           int
	specs              []FailureInjectionSpec
	results            map[string]FailureInjectionResult
	byRequest          map[int]FailureInjectionSpec
	operationByFailure map[string]string
}

type modelFailureRequestIndexKey struct{}
type modelFailureOperationKey struct{}

func newModelFailureController(rawBaseURL string, specs []FailureInjectionSpec) (*modelFailureController, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	upstream, err := url.Parse(rawBaseURL)
	if err != nil || upstream.Hostname() == "" {
		return nil, fmt.Errorf("create model failure controller: invalid upstream")
	}
	origin := &url.URL{Scheme: upstream.Scheme, Host: upstream.Host}
	var controller *modelFailureController
	reverse := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			path, rawPath := request.In.URL.Path, request.In.URL.RawPath
			request.SetURL(origin)
			request.Out.URL.Path, request.Out.URL.RawPath = path, rawPath
			request.Out.Host = upstream.Host
		},
		ErrorHandler: func(writer http.ResponseWriter, _ *http.Request, _ error) {
			writeInjectedModelError(writer, http.StatusBadGateway, "evaluation_upstream_unavailable")
		},
		ModifyResponse: func(response *http.Response) error {
			requestIndex, _ := response.Request.Context().Value(modelFailureRequestIndexKey{}).(int)
			operationKey, _ := response.Request.Context().Value(modelFailureOperationKey{}).(string)
			if controller != nil && requestIndex > 0 && response.StatusCode >= 200 && response.StatusCode < 300 {
				controller.markRecovered(requestIndex, operationKey)
			}
			return nil
		},
	}
	controller = &modelFailureController{
		basePath: upstream.EscapedPath(), specs: append([]FailureInjectionSpec(nil), specs...),
		results: map[string]FailureInjectionResult{}, byRequest: map[int]FailureInjectionSpec{}, operationByFailure: map[string]string{},
	}
	for _, spec := range specs {
		controller.results[spec.ID] = FailureInjectionResult{ID: spec.ID}
		controller.byRequest[spec.RequestIndex] = spec
	}
	controller.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		operationKey := strings.TrimSpace(request.Header.Get("Idempotency-Key"))
		controller.mu.Lock()
		controller.requests++
		requestIndex := controller.requests
		spec, inject := controller.byRequest[requestIndex]
		if inject {
			result := controller.results[spec.ID]
			result.Injected = true
			controller.results[spec.ID] = result
			controller.operationByFailure[spec.ID] = operationKey
		}
		controller.mu.Unlock()
		if inject {
			writeInjectedModelError(writer, spec.StatusCode, spec.ID)
			return
		}
		contextWithIndex := context.WithValue(request.Context(), modelFailureRequestIndexKey{}, requestIndex)
		request = request.WithContext(context.WithValue(contextWithIndex, modelFailureOperationKey{}, operationKey))
		reverse.ServeHTTP(writer, request)
	}))
	return controller, nil
}

func (controller *modelFailureController) markRecovered(requestIndex int, operationKey string) {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	for _, spec := range controller.specs {
		result := controller.results[spec.ID]
		injectedOperation := controller.operationByFailure[spec.ID]
		if result.Injected && !result.Recovered && requestIndex > spec.RequestIndex && injectedOperation != "" && operationKey == injectedOperation {
			result.Recovered = true
			controller.results[spec.ID] = result
		}
	}
}

func (controller *modelFailureController) BaseURL() string {
	return controller.server.URL + controller.basePath
}

func (controller *modelFailureController) Results() []FailureInjectionResult {
	controller.mu.Lock()
	defer controller.mu.Unlock()
	results := make([]FailureInjectionResult, 0, len(controller.results))
	for _, result := range controller.results {
		results = append(results, result)
	}
	sort.Slice(results, func(i, j int) bool { return results[i].ID < results[j].ID })
	return results
}

func (controller *modelFailureController) Close() { controller.server.Close() }

func writeInjectedModelError(writer http.ResponseWriter, status int, code string) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Retry-After", "0")
	writer.Header().Set("X-Domainry-Evaluation-Failure-ID", code)
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(map[string]any{"error": map[string]string{"type": "evaluation_injected_failure", "code": code, "message": "transient model failure injected by evaluator"}})
}
