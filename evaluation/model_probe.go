package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	modelCatalogProbeTimeout = 10 * time.Second
	maxModelCatalogBytes     = 1 << 20
)

// ProbeModelCatalog performs an explicit, read-only readiness check against
// the OpenAI-compatible model catalog. It verifies both the configured
// credential and the exact frozen model ID without issuing a billable model
// generation request. Callers must opt in; the deterministic suite preflight
// remains network-free.
func ProbeModelCatalog(ctx context.Context, model ModelSpec) error {
	endpoint, err := url.Parse(model.BaseURL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Scheme != "http" && endpoint.Scheme != "https" {
		return fmt.Errorf("evaluation model catalog endpoint is invalid")
	}
	credential := os.Getenv(model.CredentialEnv)
	if strings.TrimSpace(credential) == "" {
		return fmt.Errorf("evaluation model credential environment %q is not set", model.CredentialEnv)
	}
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/models"
	endpoint.RawPath = ""

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return fmt.Errorf("create model catalog readiness probe: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	// Verdent Gateway treats x-api-key as the opaque downstream model
	// credential. A Bearer value is instead authenticated as a Passport user
	// before the request reaches the model provider. Keep the probe aligned
	// with the production Agent model client so readiness checks exercise the
	// same authentication boundary as the evaluated traffic.
	if strings.EqualFold(strings.TrimSpace(model.Provider), "gateway") {
		request.Header.Set("x-api-key", strings.TrimSpace(credential))
	} else {
		request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(credential))
	}
	client := &http.Client{
		Timeout: modelCatalogProbeTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("request model catalog readiness probe: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("model catalog readiness probe returned HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxModelCatalogBytes+1))
	if err != nil {
		return fmt.Errorf("read model catalog readiness probe: %w", err)
	}
	if len(raw) > maxModelCatalogBytes {
		return fmt.Errorf("model catalog readiness probe exceeds %d bytes", maxModelCatalogBytes)
	}
	var catalog struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err = json.Unmarshal(raw, &catalog); err != nil {
		return fmt.Errorf("decode model catalog readiness probe: %w", err)
	}
	for _, item := range catalog.Data {
		if item.ID == model.Model {
			return nil
		}
	}
	return fmt.Errorf("frozen model %q is unavailable in the authenticated catalog", model.Model)
}
