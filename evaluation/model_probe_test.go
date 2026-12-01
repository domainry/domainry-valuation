package evaluation

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProbeModelCatalogValidatesCredentialAndFrozenModel(t *testing.T) {
	const credential = "catalog-probe-secret"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/gateway/v1/models" || request.Header.Get("Authorization") != "Bearer "+credential {
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(writer, `{"object":"list","data":[{"id":"other"},{"id":"deepseek-v4.1-flash"}]}`)
	}))
	defer server.Close()
	t.Setenv("DOMAINRY_MODEL_PROBE_KEY", credential)

	model := ModelSpec{Provider: "compatible", BaseURL: server.URL + "/gateway/v1", Model: "deepseek-v4.1-flash", CredentialEnv: "DOMAINRY_MODEL_PROBE_KEY"}
	if err := ProbeModelCatalog(t.Context(), model); err != nil {
		t.Fatalf("probe model catalog: %v", err)
	}
}

func TestProbeModelCatalogUsesGatewayAPIKeyHeader(t *testing.T) {
	const credential = "catalog-probe-secret"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/v1/models" || request.Header.Get("x-api-key") != credential || request.Header.Get("Authorization") != "" {
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(writer, `{"object":"list","data":[{"id":"deepseek-v4.1-flash"}]}`)
	}))
	defer server.Close()
	t.Setenv("DOMAINRY_MODEL_PROBE_KEY", credential)

	model := ModelSpec{Provider: "gateway", BaseURL: server.URL + "/v1", Model: "deepseek-v4.1-flash", CredentialEnv: "DOMAINRY_MODEL_PROBE_KEY"}
	if err := ProbeModelCatalog(t.Context(), model); err != nil {
		t.Fatalf("probe gateway model catalog: %v", err)
	}
}

func TestProbeModelCatalogFailsClosedWithoutLeakingCredential(t *testing.T) {
	const credential = "catalog-probe-secret"
	tests := []struct {
		name   string
		status int
		body   string
		model  string
		want   string
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, body: `{"error":"catalog-probe-secret"}`, model: "deepseek-v4.1-flash", want: "HTTP 401"},
		{name: "missing model", status: http.StatusOK, body: `{"data":[{"id":"other"}]}`, model: "deepseek-v4.1-flash", want: "unavailable"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(test.status)
				_, _ = fmt.Fprint(writer, test.body)
			}))
			defer server.Close()
			t.Setenv("DOMAINRY_MODEL_PROBE_KEY", credential)
			err := ProbeModelCatalog(t.Context(), ModelSpec{BaseURL: server.URL + "/v1", Model: test.model, CredentialEnv: "DOMAINRY_MODEL_PROBE_KEY"})
			if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), credential) {
				t.Fatalf("probe error=%q, want %q without credential", err, test.want)
			}
		})
	}
}

func TestProbeModelCatalogRejectsRedirect(t *testing.T) {
	var targetCalled atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalled.Store(true) }))
	defer target.Close()
	server := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer server.Close()
	t.Setenv("DOMAINRY_MODEL_PROBE_KEY", "catalog-probe-secret")

	err := ProbeModelCatalog(t.Context(), ModelSpec{BaseURL: server.URL + "/v1", Model: "deepseek-v4.1-flash", CredentialEnv: "DOMAINRY_MODEL_PROBE_KEY"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 307") || targetCalled.Load() {
		t.Fatalf("redirect probe error=%v target_called=%t", err, targetCalled.Load())
	}
}
