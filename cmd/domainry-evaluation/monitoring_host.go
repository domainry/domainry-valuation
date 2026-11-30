package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	evaluationmonitoring "github.com/domainry/domainry-evaluation/monitoring"
	"github.com/domainry/domainry-foundation/telemetry"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	"github.com/domainry/domainry-monitoring-sdk/openmetrics"
	"github.com/domainry/domainry-monitoring-sdk/targethttp"
)

type evaluationMonitoringSource struct {
	provider *evaluationmonitoring.Provider
	version  string
}

func (source evaluationMonitoringSource) Identity() monitoringcontract.Identity {
	return monitoringcontract.Identity{ServiceName: "domainry-evaluation", ServiceVersion: source.version}
}

func (source evaluationMonitoringSource) Providers() []monitoringmodulehost.Provider {
	return []monitoringmodulehost.Provider{source.provider}
}

func (source evaluationMonitoringSource) ResolveTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	return source.provider.ResolveTraceDetail(ctx, request, principal)
}

type evaluationRunMonitor struct {
	state    *evaluationmonitoring.State
	server   *http.Server
	listener net.Listener
	serveErr chan error
	address  string
}

func openEvaluationRunMonitor(address, token, version string) (*evaluationRunMonitor, error) {
	address, token = strings.TrimSpace(address), strings.TrimSpace(token)
	if address == "" || token == "" {
		return nil, errors.New("evaluation monitoring address and token are required")
	}
	state := evaluationmonitoring.NewState()
	provider, err := evaluationmonitoring.NewProvider(state, "saas")
	if err != nil {
		return nil, err
	}
	source := evaluationMonitoringSource{provider: provider, version: strings.TrimSpace(version)}
	target, err := targethttp.New(targethttp.Config{Application: monitoringsdk.ApplicationRef{RuntimeID: "evaluation"}, Host: source, Token: token})
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /live", telemetry.HTTPRoute("/live", http.HandlerFunc(evaluationHealth)))
	mux.Handle("GET /ready", telemetry.HTTPRoute("/ready", http.HandlerFunc(evaluationHealth)))
	mux.Handle("GET /metrics", telemetry.HTTPRoute("/metrics", http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Cache-Control", "no-store")
		response.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if err := openmetrics.WriteHost(request.Context(), response, "evaluation", source); err != nil {
			http.Error(response, "monitoring unavailable", http.StatusServiceUnavailable)
		}
	})))
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, monitoringsdk.InternalDescriptorPath},
		{http.MethodGet, monitoringsdk.InternalSnapshotPath},
		{http.MethodPost, monitoringsdk.InternalTraceDetailPath},
	} {
		pattern := route.method + " " + route.path
		mux.Handle(pattern, telemetry.HTTPRoute(route.path, target.Routes()))
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	server := &http.Server{
		Handler:           telemetry.HTTPServerMiddleware(telemetry.HTTPServerConfig{ListenerGroup: "ops", TracerName: "github.com/domainry/domainry-evaluation/monitoring"}, mux),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	monitor := &evaluationRunMonitor{state: state, server: server, listener: listener, serveErr: make(chan error, 1), address: listener.Addr().String()}
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		monitor.serveErr <- err
	}()
	return monitor, nil
}

func evaluationHealth(response http.ResponseWriter, _ *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write([]byte("{\"status\":\"ok\"}\n"))
}

func (monitor *evaluationRunMonitor) State() *evaluationmonitoring.State { return monitor.state }
func (monitor *evaluationRunMonitor) Address() string                    { return monitor.address }

func (monitor *evaluationRunMonitor) Retain(ctx context.Context, duration time.Duration) error {
	if monitor == nil || duration <= 0 {
		return nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil
	case err := <-monitor.serveErr:
		if err != nil {
			return fmt.Errorf("evaluation monitoring listener stopped: %w", err)
		}
		return nil
	case <-timer.C:
		return nil
	}
}

func (monitor *evaluationRunMonitor) Close(ctx context.Context) error {
	if monitor == nil || monitor.server == nil {
		return nil
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return monitor.server.Shutdown(shutdown)
}

var _ monitoringmodulehost.Host = evaluationMonitoringSource{}
var _ monitoringmodulehost.TraceDetailHost = evaluationMonitoringSource{}
