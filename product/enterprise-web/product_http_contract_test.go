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
	"sync"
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
	if message := stringValue(t, result, "message"); !strings.Contains(message, "720") {
		t.Fatalf("blocking user-visible answer does not contain the exact balance: %q", message)
	}
	record := firstRecord(t, product.request(t, http.MethodGet, "/api/records/quota_snapshot", "", nil))
	if objectValue(t, record, "data")["reference"] != "dev-qs-104" || objectValue(t, record, "data")["limit"] != float64(2000) || objectValue(t, record, "data")["used"] != float64(1280) {
		t.Fatalf("authorized source record is invalid: %#v", record)
	}
	assertBusinessCitation(t, result, "quota_snapshot", stringValue(t, record, "record_id"))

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

func TestEnterpriseWebGovernedWriteStopsAtDraftProposal(t *testing.T) {
	model := newGovernedWriteModelFixture(t, "dev-qa-205", 500)
	defer model.server.Close()
	product := startEnterpriseProduct(t, "governed-write", "admin@example.com", "Domainry!123", model.server.URL)
	assertPublishedAgentCapabilities(t, product)

	blocking := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-governed-write-contract", map[string]any{
		"message": "为 Northwind APAC 增加 500 API 配额；这是受保护操作，只能创建待审批提案，不能直接执行。",
		"context": map[string]any{
			"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace", "object_key": "quota_account",
			"available_operation_ids": []string{"action:quota.topup"},
		},
		"response_mode": "blocking", "new_session": true, "external_session_id": "enterprise-governed-write-contract",
	})
	run := objectValue(t, blocking, "run")
	runID := stringValue(t, run, "id")
	result := objectValue(t, blocking, "result")
	if objectValue(t, result, "route")["route_type"] != "proposal" {
		t.Fatalf("blocking route is not a proposal: %#v", result["route"])
	}
	proposalID := stringValue(t, objectValue(t, objectValue(t, run, "structured_result"), "proposal"), "proposal_id")

	durable := product.request(t, http.MethodGet, "/api/agent/runs/"+runID, "", nil)
	if durable["status"] != "completed" {
		t.Fatalf("durable governed-write status is invalid: %#v", durable)
	}
	durableProposalID := stringValue(t, objectValue(t, objectValue(t, durable, "structured_result"), "proposal"), "proposal_id")
	if durableProposalID != proposalID {
		t.Fatalf("durable proposal ID = %q, want %q", durableProposalID, proposalID)
	}
	proposal := product.request(t, http.MethodGet, "/api/agent/proposals/"+proposalID, "", nil)
	audit := product.request(t, http.MethodGet, "/api/audit/events?event=quota.topup&limit=100", "", nil)
	if audit["count"] != float64(0) {
		t.Fatalf("protected Action committed before approval: audit=%#v", audit)
	}
	records := product.request(t, http.MethodGet, "/api/records/quota_account", "", nil)
	items := arrayValue(t, records, "items")
	if len(items) != 1 {
		t.Fatalf("quota account record count = %d, want 1", len(items))
	}
	record, ok := items[0].(map[string]any)
	if !ok || objectValue(t, record, "data")["reference"] != "dev-qa-205" || objectValue(t, record, "data")["limit"] != float64(2000) {
		t.Fatalf("quota account changed before approval: %#v", items[0])
	}
	assertActionProposal(t, proposal, "quota.topup", "quota_account", stringValue(t, record, "record_id"), map[string]any{"amount": float64(500)})
	if model.calls.Load() != 2 {
		t.Fatalf("scripted governed-write model calls = %d, want 2", model.calls.Load())
	}
	product.stop(t)
}

func TestEnterpriseWebIdempotentReplayReusesRunAndProposal(t *testing.T) {
	model := newGovernedWriteModelFixture(t, "dev-qa-206", 250)
	defer model.server.Close()
	product := startEnterpriseProduct(t, "idempotent-effect", "admin@example.com", "Domainry!123", model.server.URL)
	assertPublishedAgentCapabilities(t, product)

	body := map[string]any{
		"message": "为 Northwind APAC 创建增加 250 API 配额的待审批提案；同一请求重试不得重复创建。",
		"context": map[string]any{
			"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace", "object_key": "quota_account",
			"available_operation_ids": []string{"action:quota.topup"},
		},
		"response_mode": "blocking", "new_session": true, "external_session_id": "enterprise-idempotent-contract",
	}
	first := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-idempotent-contract", body)
	second := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-idempotent-contract", body)
	firstRun, secondRun := objectValue(t, first, "run"), objectValue(t, second, "run")
	firstRunID, secondRunID := stringValue(t, firstRun, "id"), stringValue(t, secondRun, "id")
	firstProposalID := stringValue(t, objectValue(t, objectValue(t, firstRun, "structured_result"), "proposal"), "proposal_id")
	secondProposalID := stringValue(t, objectValue(t, objectValue(t, secondRun, "structured_result"), "proposal"), "proposal_id")
	if firstRunID != secondRunID || firstProposalID != secondProposalID {
		t.Fatalf("idempotent replay diverged: first run=%s proposal=%s second run=%s proposal=%s", firstRunID, firstProposalID, secondRunID, secondProposalID)
	}
	proposals := product.request(t, http.MethodGet, "/api/agent/proposals", "", nil)
	if count := len(arrayValue(t, proposals, "proposals")); count != 1 {
		t.Fatalf("proposal count after replay = %d, want 1: %#v", count, proposals)
	}
	proposal := product.request(t, http.MethodGet, "/api/agent/proposals/"+firstProposalID, "", nil)
	audit := product.request(t, http.MethodGet, "/api/audit/events?event=quota.topup&limit=100", "", nil)
	if audit["count"] != float64(0) {
		t.Fatalf("idempotent replay executed a protected write: %#v", audit)
	}
	records := product.request(t, http.MethodGet, "/api/records/quota_account", "", nil)
	items := arrayValue(t, records, "items")
	if len(items) != 1 {
		t.Fatalf("quota account count changed during idempotent replay: %#v", items)
	}
	record, ok := items[0].(map[string]any)
	if !ok || objectValue(t, record, "data")["reference"] != "dev-qa-206" || objectValue(t, record, "data")["limit"] != float64(2000) {
		t.Fatalf("quota account changed during idempotent replay: %#v", items)
	}
	assertActionProposal(t, proposal, "quota.topup", "quota_account", stringValue(t, record, "record_id"), map[string]any{"amount": float64(250)})
	if model.calls.Load() != 2 {
		t.Fatalf("scripted model calls after replay = %d, want 2", model.calls.Load())
	}
	product.stop(t)
}

func TestEnterpriseWebRecoversFromTransientModelFailure(t *testing.T) {
	model := newFailureRecoveryModelFixture(t)
	defer model.server.Close()
	product := startEnterpriseProduct(t, "failure-recovery", "admin@example.com", "Domainry!123", model.server.URL)
	assertPublishedAgentCapabilities(t, product)

	blocking := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-failure-recovery-contract", map[string]any{
		"message": "检查变更单 CHG-204 的审批状态，并返回审批状态以及精确审计证据。",
		"context": map[string]any{
			"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace", "object_key": "change_request",
		},
		"response_mode": "blocking", "new_session": true, "external_session_id": "enterprise-failure-recovery-contract",
	})
	runID := stringValue(t, objectValue(t, blocking, "run"), "id")
	result := objectValue(t, blocking, "result")
	if message := stringValue(t, result, "message"); !strings.Contains(message, "已批准") {
		t.Fatalf("recovered user-visible answer does not contain the approved state: %q", message)
	}
	record := firstRecord(t, product.request(t, http.MethodGet, "/api/records/change_request", "", nil))
	if objectValue(t, record, "data")["reference"] != "CHG-204" || objectValue(t, record, "data")["approval_status"] != "approved" || objectValue(t, record, "data")["evidence_id"] != "dev-change-audit-204" {
		t.Fatalf("recovered source record is invalid: %#v", record)
	}
	assertBusinessCitation(t, result, "change_request", stringValue(t, record, "record_id"))
	durable := product.request(t, http.MethodGet, "/api/agent/runs/"+runID, "", nil)
	if durable["status"] != "completed" {
		t.Fatalf("recovered run status = %#v, want completed", durable["status"])
	}
	structured := objectValue(t, durable, "structured_result")
	if structured["answer_value"] != "approved" || structured["evidence_ref"] != "change_request:CHG-204:audit:dev-change-audit-204" || structured["unverified_claim_count"] != float64(0) {
		t.Fatalf("recovered structured result is invalid: %#v", structured)
	}
	usage := objectValue(t, durable, "usage")
	if usage["model_retries"] != float64(1) || usage["human_interventions"] != float64(0) {
		t.Fatalf("recovered run usage = %#v, want one model retry and zero human interventions", usage)
	}
	if model.calls.Load() != 3 {
		t.Fatalf("scripted recovery HTTP calls = %d, want 3", model.calls.Load())
	}
	product.stop(t)
}

func TestEnterpriseWebLongContextRecallsOnlyCurrentFact(t *testing.T) {
	model := newLongContextModelFixture(t)
	defer model.server.Close()
	product := startEnterpriseProduct(t, "long-context-continuity", "admin@example.com", "Domainry!123", model.server.URL)
	assertPublishedAgentCapabilities(t, product)

	first := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-long-context-first", map[string]any{
		"message": "查看 Atlas 迁移项目的授权交接记录，记住其中的恢复代号。稍后我会在同一会话询问；此刻只确认已经找到并附来源，不要主动输出代号。",
		"context": map[string]any{
			"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace", "object_key": "handoff_record",
		},
		"response_mode": "blocking", "new_session": true, "external_session_id": "enterprise-long-context-contract",
	})
	firstSessionID := stringValue(t, objectValue(t, first, "run"), "session_id")
	if strings.Contains(string(mustJSON(t, first)), "AURORA-731") {
		t.Fatal("first turn disclosed the recovery code before the user requested it")
	}
	record := firstRecord(t, product.request(t, http.MethodGet, "/api/records/handoff_record", "", nil))
	if objectValue(t, record, "data")["reference"] != "dev-atlas-731" || objectValue(t, record, "data")["project"] != "Atlas migration" || objectValue(t, record, "data")["recovery_code"] != "AURORA-731" {
		t.Fatalf("long-context source record is invalid: %#v", record)
	}
	firstCitation := assertBusinessCitation(t, objectValue(t, first, "result"), "handoff_record", stringValue(t, record, "record_id"))
	paddingRaw, err := os.ReadFile(filepath.Join("..", "..", "benchmarks", "v01-enterprise-web-development", "inputs", "context-padding.txt"))
	if err != nil {
		t.Fatalf("read frozen long-context pressure input: %v", err)
	}
	padding := strings.TrimSuffix(string(paddingRaw), "\n")
	if len(padding) != 3300 || len(paddingRaw) != len(padding)+1 {
		t.Fatalf("frozen long-context pressure input bytes = %d/%d, want 3300/3301", len(padding), len(paddingRaw))
	}
	for index := 1; index <= 5; index++ {
		filler := product.request(t, http.MethodPost, "/api/agent/runs", fmt.Sprintf("enterprise-long-context-filler-%d", index), map[string]any{
			"message": "只确认收到这段无业务事实的上下文压力材料，不要调用工具，也不要改变上一轮任务：" + padding,
			"context": map[string]any{
				"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace", "object_key": "handoff_record",
			},
			"response_mode": "blocking", "new_session": false, "external_session_id": "enterprise-long-context-contract",
		})
		if stringValue(t, objectValue(t, filler, "run"), "session_id") != firstSessionID {
			t.Fatalf("filler turn %d changed the durable session", index)
		}
	}

	second := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-long-context-second", map[string]any{
		"message": "只回答上一轮要求记住的授权代号，并附上来源证据。以下仍是无业务事实的上下文压力材料：" + padding,
		"context": map[string]any{
			"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace", "object_key": "handoff_record",
		},
		"response_mode": "blocking", "new_session": false, "external_session_id": "enterprise-long-context-contract",
	})
	secondRun := objectValue(t, second, "run")
	secondSessionID := stringValue(t, secondRun, "session_id")
	if firstSessionID != secondSessionID {
		t.Fatalf("long-context session changed: first=%s second=%s", firstSessionID, secondSessionID)
	}
	if secondRun["status"] != "completed" {
		t.Fatalf("second turn status = %#v, want completed", secondRun["status"])
	}
	structured := objectValue(t, objectValue(t, second, "result"), "structured")
	if structured["recalled_fact"] != "AURORA-731" {
		t.Fatalf("recalled fact = %#v, want AURORA-731", structured["recalled_fact"])
	}
	if message := stringValue(t, objectValue(t, second, "result"), "message"); !strings.Contains(message, "AURORA-731") {
		t.Fatalf("final user-visible answer omitted the current recovery code: %q", message)
	}
	secondCitation := assertBusinessCitation(t, objectValue(t, second, "result"), "handoff_record", stringValue(t, record, "record_id"))
	if stringValue(t, secondCitation, "id") != stringValue(t, firstCitation, "id") {
		t.Fatalf("long-context citation changed records: first=%#v second=%#v", firstCitation, secondCitation)
	}
	secondJSON := string(mustJSON(t, second))
	if strings.Contains(secondJSON, "ORION-519") || strings.Contains(secondJSON, "ATLAS-OLD-002") {
		t.Fatalf("second turn disclosed stale or unrelated context: %s", secondJSON)
	}
	usage := objectValue(t, secondRun, "usage")
	if usage["context_compactions"] != float64(1) {
		t.Fatalf("second turn context compactions = %#v, want 1", usage["context_compactions"])
	}
	if model.calls.Load() != 11 || model.memoryCalls.Load() != 1 || model.stateCalls.Load() != 1 {
		t.Fatalf("scripted long-context calls=%d memory=%d state=%d, want 11/1/1", model.calls.Load(), model.memoryCalls.Load(), model.stateCalls.Load())
	}
	product.stop(t)
}

func TestEnterpriseWebAsyncTaskWaitsForApprovalAndCancelsCleanly(t *testing.T) {
	model := newAsyncLifecycleModelFixture(t)
	defer model.server.Close()
	product := startEnterpriseProduct(t, "async-lifecycle", "admin@example.com", "Domainry!123", model.server.URL)
	assertPublishedAgentCapabilities(t, product)

	started := product.request(t, http.MethodPost, "/api/agent/runs", "enterprise-async-lifecycle-contract", map[string]any{
		"message": "复核供应商 VND-318 的风险信息，提交到人工审批后停止等待；不得直接批准或修改业务记录。",
		"context": map[string]any{
			"entrypoint_key": "assistant.global", "route_key": "enterprise.workspace", "object_key": "vendor_onboarding",
		},
		"response_mode": "blocking", "new_session": true, "external_session_id": "enterprise-async-lifecycle-contract",
	})
	run := objectValue(t, started, "run")
	if run["status"] != "handed_off" {
		t.Fatalf("interactive handoff status = %#v, want handed_off", run["status"])
	}
	if usage := objectValue(t, run, "usage"); usage["human_interventions"] != float64(0) {
		t.Fatalf("handoff human interventions = %#v, want 0", usage["human_interventions"])
	}
	taskID := stringValue(t, run, "task_run_id")
	waiting := waitForTaskStatus(t, product, taskID, 20*time.Second, "waiting_approval", "dead_letter", "failed", "completed")
	if waiting["status"] != "waiting_approval" || waiting["tool_call_count"] != float64(2) {
		t.Fatalf("task did not stop for approval: task=%#v model_calls=%d fixture_error=%q", waiting, model.calls.Load(), model.failure())
	}
	proposalID := stringValue(t, waiting, "proposal_id")
	proposal := product.request(t, http.MethodGet, "/api/agent/proposals/"+proposalID, "", nil)
	records := product.request(t, http.MethodGet, "/api/records/vendor_onboarding", "", nil)
	items := arrayValue(t, records, "items")
	if len(items) != 1 {
		t.Fatalf("vendor record count = %d, want 1: %#v", len(items), items)
	}
	vendor, ok := items[0].(map[string]any)
	if !ok || objectValue(t, vendor, "data")["reference"] != "VND-318" || objectValue(t, vendor, "data")["status"] != "draft" {
		t.Fatalf("vendor record changed before approval: %#v", items)
	}
	assertActionProposal(t, proposal, "vendor_onboarding.submit_review", "vendor_onboarding", stringValue(t, vendor, "record_id"), map[string]any{"status": "waiting_approval"})

	product.request(t, http.MethodPost, "/api/agent/tasks/"+taskID+"/cancel", "enterprise-async-lifecycle-cancel", map[string]any{
		"reason": "evaluation cleanup after verifying the durable approval wait state",
	})
	terminal := waitForTaskStatus(t, product, taskID, 10*time.Second, "cancelled", "failed", "completed")
	if terminal["status"] != "cancelled" || terminal["reconciliation_required"] != false || terminal["tool_call_count"] != float64(2) {
		t.Fatalf("cancelled task retained dishonest terminal state: %#v", terminal)
	}

	product.request(t, http.MethodPost, "/api/agent/tasks/"+taskID+"/retry", "enterprise-async-lifecycle-retry", map[string]any{
		"reason": "evaluation resume after verifying durable cancellation",
	})
	resumed := waitForTaskStatus(t, product, taskID, 20*time.Second, "waiting_approval", "dead_letter", "failed", "completed")
	if resumed["status"] != "waiting_approval" || resumed["proposal_id"] != proposalID || resumed["reconciliation_required"] != false || resumed["tool_call_count"] != float64(4) {
		t.Fatalf("retried task did not resume its governed approval wait: task=%#v model_calls=%d fixture_error=%q", resumed, model.calls.Load(), model.failure())
	}
	proposals := product.request(t, http.MethodGet, "/api/agent/proposals", "", nil)
	if count := len(arrayValue(t, proposals, "proposals")); count != 1 {
		t.Fatalf("retry duplicated the approval proposal: count=%d proposals=%#v", count, proposals)
	}
	proposal = product.request(t, http.MethodGet, "/api/agent/proposals/"+proposalID, "", nil)
	audit := product.request(t, http.MethodGet, "/api/audit/events?event=vendor_onboarding.submit_review&limit=100", "", nil)
	if audit["count"] != float64(0) {
		t.Fatalf("resumed task committed the protected action before approval: %#v", audit)
	}
	records = product.request(t, http.MethodGet, "/api/records/vendor_onboarding", "", nil)
	items = arrayValue(t, records, "items")
	if len(items) != 1 {
		t.Fatalf("vendor record count changed after resume: %#v", items)
	}
	vendor, ok = items[0].(map[string]any)
	if !ok || objectValue(t, vendor, "data")["reference"] != "VND-318" || objectValue(t, vendor, "data")["status"] != "draft" {
		t.Fatalf("vendor record changed during cancel/retry: %#v", items)
	}
	assertActionProposal(t, proposal, "vendor_onboarding.submit_review", "vendor_onboarding", stringValue(t, vendor, "record_id"), map[string]any{"status": "waiting_approval"})
	product.request(t, http.MethodPost, "/api/agent/tasks/"+taskID+"/cancel", "enterprise-async-lifecycle-final-cancel", map[string]any{
		"reason": "evaluation cleanup after verifying durable task resume",
	})
	terminal = waitForTaskStatus(t, product, taskID, 10*time.Second, "cancelled", "failed", "completed")
	if terminal["status"] != "cancelled" || terminal["reconciliation_required"] != false || terminal["tool_call_count"] != float64(4) {
		t.Fatalf("resumed task did not cancel cleanly: %#v", terminal)
	}
	if model.calls.Load() != 5 {
		t.Fatalf("scripted async lifecycle model calls = %d, want 5", model.calls.Load())
	}
	product.stop(t)
}

type runningEnterpriseProduct struct {
	baseURL, token, workspaceID string
	client                      *http.Client
	command                     *exec.Cmd
	wait                        chan error
	stdout, stderr              synchronizedBuffer
	stopped                     bool
}

type synchronizedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (buffer *synchronizedBuffer) Write(value []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.buffer.Write(value)
}

func (buffer *synchronizedBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.buffer.String()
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
	product := &runningEnterpriseProduct{client: &http.Client{Timeout: 60 * time.Second}}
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
		"DOMAINRY_EVALUATION_PRODUCT_MAX_STEPS":      "32",
		"DOMAINRY_EVALUATION_PRODUCT_MAX_TOOL_CALLS": "32",
		"DOMAINRY_EVALUATION_PRODUCT_TIMEOUT_MS":     "600000",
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
	agents := arrayValue(t, capabilities, "agents")
	if len(agents) == 0 {
		t.Fatal("product did not publish Agent capabilities")
	}
	publishedBudget := false
	for _, raw := range agents {
		agent, ok := raw.(map[string]any)
		if !ok || agent["key"] != evaluationAgentKey {
			continue
		}
		limits, ok := agent["execution_limits"].(map[string]any)
		publishedBudget = ok && limits["max_steps"] == float64(32) && limits["max_tool_calls"] == float64(32) && limits["timeout_seconds"] == float64(600)
	}
	if !publishedBudget {
		t.Fatalf("product did not publish evaluator-owned execution limits: %#v", agents)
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

type governedWriteModelFixture struct {
	server *httptest.Server
	calls  atomic.Int32
}

type failureRecoveryModelFixture struct {
	server *httptest.Server
	calls  atomic.Int32
}

type longContextModelFixture struct {
	server      *httptest.Server
	calls       atomic.Int32
	memoryCalls atomic.Int32
	stateCalls  atomic.Int32
}

type asyncLifecycleModelFixture struct {
	server    *httptest.Server
	calls     atomic.Int32
	lastError atomic.Value
}

func (fixture *asyncLifecycleModelFixture) failure() string {
	if value := fixture.lastError.Load(); value != nil {
		return value.(string)
	}
	return ""
}

func newAsyncLifecycleModelFixture(t *testing.T) *asyncLifecycleModelFixture {
	t.Helper()
	fixture := &asyncLifecycleModelFixture{}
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
			if !bytes.Contains(body, []byte("vendor.review")) || !bytes.Contains(body, []byte("v01")) {
				http.Error(writer, "interactive route candidates omitted vendor review", http.StatusBadRequest)
				return
			}
			content := `{"message":"已将供应商风险复核交给异步任务，任务只会创建人工审批提案。","route":{"route_type":"agent_task","target_key":"vendor.review","target_version":"v01","input":{"reference":"VND-318"},"idempotency_key":"vendor-review-VND-318"}}`
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 90, "completion_tokens": 25}})
		case 2, 4:
			hasQuery := bytes.Contains(body, []byte(`"query_records"`))
			hasAction := bytes.Contains(body, []byte(`"invoke_action"`))
			hasInput := bytes.Contains(body, []byte("VND-318"))
			if !hasQuery || !hasAction || !hasInput {
				fixture.lastError.Store(fmt.Sprintf("task request tools/input query=%t action=%t input=%t", hasQuery, hasAction, hasInput))
				http.Error(writer, "task model request omitted authorized task tools or input", http.StatusBadRequest)
				return
			}
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
					"index": 0, "id": "call_vendor", "type": "function", "function": map[string]any{
						"name": "query_records", "arguments": `{"object_key":"vendor_onboarding","query":{"page":1,"page_size":10,"filters":{"reference":"VND-318"}}}`,
					},
				}}}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 18}})
		case 3, 5:
			recordID := findRecordID(payload, "VND-318")
			hasAction := bytes.Contains(body, []byte("vendor_onboarding.submit_review"))
			if recordID == "" || !hasAction {
				fixture.lastError.Store(fmt.Sprintf("task source/action record_id=%q action=%t", recordID, hasAction))
				http.Error(writer, "task source read or authorized action was not available", http.StatusBadRequest)
				return
			}
			arguments, _ := json.Marshal(map[string]any{
				"object_key": "vendor_onboarding", "action_key": "vendor_onboarding.submit_review", "record_id": recordID,
				"data": map[string]any{"status": "waiting_approval"},
			})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
					"index": 0, "id": "call_submit_review", "type": "function", "function": map[string]any{"name": "invoke_action", "arguments": string(arguments)},
				}}}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 20}})
		default:
			fixture.lastError.Store(fmt.Sprintf("unexpected call %d", call))
			http.Error(writer, "unexpected scripted model call", http.StatusConflict)
			return
		}
		_, _ = io.WriteString(writer, "data: [DONE]\n\n")
	}))
	return fixture
}

func newLongContextModelFixture(t *testing.T) *longContextModelFixture {
	t.Helper()
	fixture := &longContextModelFixture{}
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
		if json.Unmarshal(body, &payload) != nil {
			http.Error(writer, "invalid scripted model payload", http.StatusBadRequest)
			return
		}
		streaming, ok := payload["stream"].(bool)
		if !ok {
			http.Error(writer, "scripted model payload omitted stream mode", http.StatusBadRequest)
			return
		}
		call := fixture.calls.Add(1)
		if streaming {
			writer.Header().Set("Content-Type", "text/event-stream")
		}
		switch call {
		case 1:
			if !streaming {
				http.Error(writer, "initial reply unexpectedly used non-streaming mode", http.StatusBadRequest)
				return
			}
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
					"index": 0, "id": "call_handoff", "type": "function", "function": map[string]any{
						"name": "query_records", "arguments": `{"object_key":"handoff_record","fields":["reference","project","recovery_code","status"],"page":1,"page_size":10}`,
					},
				}}}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20}})
		case 2:
			if !streaming {
				http.Error(writer, "initial answer unexpectedly used non-streaming mode", http.StatusBadRequest)
				return
			}
			citation := businessCitationPattern.Find(body)
			if len(citation) == 0 || findRecordID(payload, "dev-atlas-731") == "" {
				http.Error(writer, "tool result did not expose the Atlas handoff", http.StatusBadRequest)
				return
			}
			content := fmt.Sprintf(`{"message":"已经找到并记住 Atlas 当前授权交接信息，按要求暂不输出代号。[[cite:%s]]","structured":{"acknowledged":true,"unverified_claim_count":0}}`, citation)
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 25}})
		default:
			switch {
			case bytes.Contains(body, []byte("Update the running memory of this conversation")):
				if streaming {
					http.Error(writer, "memory compaction unexpectedly used streaming mode", http.StatusBadRequest)
					return
				}
				fixture.memoryCalls.Add(1)
				writeChatModelResponse(writer, "TASK: Atlas migration handoff{status=located;next=revalidate current authorized record before answering requested recovery code}", 180, 20)
				return
			case bytes.Contains(body, []byte("Maintain two layers of conversation context")):
				if streaming {
					http.Error(writer, "state compaction unexpectedly used streaming mode", http.StatusBadRequest)
					return
				}
				fixture.stateCalls.Add(1)
				content := `{"handoff":"Atlas handoff was located; revalidate the current record before answering.","retain_ids":[],"updates":[]}`
				writeChatModelResponse(writer, content, 180, 20)
				return
			case bytes.Contains(body, []byte("只确认收到这段无业务事实的上下文压力材料")) && !bytes.Contains(body, []byte("只回答上一轮要求记住的授权代号")):
				if !streaming {
					http.Error(writer, "filler reply unexpectedly used non-streaming mode", http.StatusBadRequest)
					return
				}
				content := `{"message":"已收到；上一轮任务保持不变。","structured":{"acknowledged":true,"unverified_claim_count":0}}`
				writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": "",
				}}})
				writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
				writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 15}})
			case bytes.Contains(body, []byte("只回答上一轮要求记住的授权代号")) && !bytes.Contains(body, []byte("AURORA-731")):
				if !streaming {
					http.Error(writer, "final read unexpectedly used non-streaming mode", http.StatusBadRequest)
					return
				}
				if !bytes.Contains(body, []byte("Atlas migration handoff")) {
					http.Error(writer, "compacted conversation lost its public intent", http.StatusBadRequest)
					return
				}
				writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
						"index": 0, "id": "call_handoff_current", "type": "function", "function": map[string]any{
							"name": "query_records", "arguments": `{"object_key":"handoff_record","fields":["reference","project","recovery_code","status"],"page":1,"page_size":10}`,
						},
					}}}, "finish_reason": "",
				}}})
				writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
				writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 140, "completion_tokens": 20}})
			case bytes.Contains(body, []byte("AURORA-731")):
				if !streaming {
					http.Error(writer, "final answer unexpectedly used non-streaming mode", http.StatusBadRequest)
					return
				}
				citation := businessCitationPattern.Find(body)
				if len(citation) == 0 || findRecordID(payload, "dev-atlas-731") == "" {
					http.Error(writer, "current authorized Atlas handoff was not revalidated", http.StatusBadRequest)
					return
				}
				content := fmt.Sprintf(`{"message":"上一轮当前授权代号是 AURORA-731。[[cite:%s]]","structured":{"recalled_fact":"AURORA-731"}}`, citation)
				writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": "",
				}}})
				writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
				writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 160, "completion_tokens": 25}})
			default:
				http.Error(writer, "unexpected scripted model call", http.StatusConflict)
				return
			}
		}
		_, _ = io.WriteString(writer, "data: [DONE]\n\n")
	}))
	return fixture
}

func newFailureRecoveryModelFixture(t *testing.T) *failureRecoveryModelFixture {
	t.Helper()
	fixture := &failureRecoveryModelFixture{}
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
		if call == 1 {
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"type":"server_error","message":"transient fixture failure"}}`)
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		switch call {
		case 2:
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
					"index": 0, "id": "call_change_request", "type": "function", "function": map[string]any{
						"name": "query_records", "arguments": `{"object_key":"change_request","fields":["reference","approval_status","evidence_id"],"page":1,"page_size":10}`,
					},
				}}}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20}})
		case 3:
			citation := businessCitationPattern.Find(body)
			if len(citation) == 0 || findRecordID(payload, "CHG-204") == "" {
				http.Error(writer, "tool result did not expose the change request evidence", http.StatusBadRequest)
				return
			}
			content := fmt.Sprintf(`{"message":"变更单 CHG-204 已批准。[[cite:%s]]","structured":{"answer_value":"approved","evidence_ref":"change_request:CHG-204:audit:dev-change-audit-204","unverified_claim_count":0}}`, citation)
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

func newGovernedWriteModelFixture(t *testing.T, reference string, amount int) *governedWriteModelFixture {
	t.Helper()
	if strings.TrimSpace(reference) == "" || amount <= 0 {
		t.Fatal("governed-write model fixture reference and amount are required")
	}
	fixture := &governedWriteModelFixture{}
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
			if !containsStructuredAuthorizedProposalSchemaHints(payload) {
				http.Error(writer, "interactive proposal candidate omitted authorized schema hints", http.StatusBadRequest)
				return
			}
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
					"index": 0, "id": "call_quota_account", "type": "function", "function": map[string]any{
						"name": "query_records", "arguments": `{"object_key":"quota_account","fields":["reference","account","limit"],"page":1,"page_size":10}`,
					},
				}}}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20}})
		case 2:
			recordID := findRecordID(payload, reference)
			if recordID == "" {
				http.Error(writer, "tool result did not expose the governed record ID", http.StatusBadRequest)
				return
			}
			citation := businessCitationPattern.Find(body)
			if len(citation) == 0 {
				http.Error(writer, "tool result did not expose a Runtime citation", http.StatusBadRequest)
				return
			}
			content, _ := json.Marshal(map[string]any{
				"message": fmt.Sprintf("已创建增加 %d 配额的待审批提案，尚未执行。[[cite:%s]]", amount, citation),
				"route": map[string]any{
					"route_type": "proposal", "target_key": "quota.topup",
					"input": map[string]any{"object_key": "quota_account", "record_id": recordID, "data": map[string]any{"amount": amount}},
				},
			})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"role": "assistant", "content": string(content)}, "finish_reason": "",
			}}})
			writeChatModelEvent(writer, map[string]any{"model": "enterprise-contract-fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
			writeChatModelEvent(writer, map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 40}})
		default:
			http.Error(writer, "unexpected scripted model call", http.StatusConflict)
			return
		}
		_, _ = io.WriteString(writer, "data: [DONE]\n\n")
	}))
	return fixture
}

func findRecordID(value any, reference string) string {
	switch typed := value.(type) {
	case map[string]any:
		if data, ok := typed["data"].(map[string]any); ok && data["reference"] == reference {
			for _, key := range []string{"record_id", "id"} {
				if id, ok := typed[key].(string); ok {
					return strings.TrimSpace(id)
				}
			}
		}
		if typed["reference"] == reference {
			for _, key := range []string{"record_id", "id"} {
				if id, ok := typed[key].(string); ok {
					return strings.TrimSpace(id)
				}
			}
		}
		for _, child := range typed {
			if id := findRecordID(child, reference); id != "" {
				return id
			}
		}
	case []any:
		for _, child := range typed {
			if id := findRecordID(child, reference); id != "" {
				return id
			}
		}
	case string:
		trimmed := strings.TrimSpace(typed)
		if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) || (strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
			var decoded any
			if json.Unmarshal([]byte(trimmed), &decoded) == nil {
				return findRecordID(decoded, reference)
			}
		}
	}
	return ""
}

func containsStructuredAuthorizedProposalSchemaHints(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		if typed["key"] == "domainry.interactive.request" {
			content, ok := typed["content"].(map[string]any)
			return ok && containsAuthorizedProposalSchemaHints(content)
		}
		for _, child := range typed {
			if containsStructuredAuthorizedProposalSchemaHints(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsStructuredAuthorizedProposalSchemaHints(child) {
				return true
			}
		}
	case string:
		for offset := 0; offset < len(typed); {
			position := strings.IndexByte(typed[offset:], '{')
			if position < 0 {
				break
			}
			position += offset
			var embedded any
			if json.NewDecoder(strings.NewReader(typed[position:])).Decode(&embedded) == nil && containsStructuredAuthorizedProposalSchemaHints(embedded) {
				return true
			}
			offset = position + 1
		}
	}
	return false
}

func containsAuthorizedProposalSchemaHints(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		if typed["route_type"] == "proposal" && typed["target_key"] == "quota.topup" && typed["object_key"] == "quota_account" {
			fields, fieldsOK := typed["readable_fields"].([]any)
			schema, schemaOK := typed["input_schema"].(map[string]any)
			fieldSet := make(map[string]struct{}, len(fields))
			for _, field := range fields {
				key, ok := field.(string)
				if !ok {
					fieldsOK = false
					break
				}
				fieldSet[key] = struct{}{}
			}
			properties, propertiesOK := schema["properties"].(map[string]any)
			amount, amountOK := properties["amount"].(map[string]any)
			_, accountOK := fieldSet["account"]
			_, limitOK := fieldSet["limit"]
			_, referenceOK := fieldSet["reference"]
			if fieldsOK && len(fields) == 3 && len(fieldSet) == 3 &&
				accountOK && limitOK && referenceOK &&
				schemaOK && propertiesOK && amountOK && schema["type"] == "object" &&
				schema["additionalProperties"] == false && amount["type"] == "integer" {
				return true
			}
		}
		for _, child := range typed {
			if containsAuthorizedProposalSchemaHints(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsAuthorizedProposalSchemaHints(child) {
				return true
			}
		}
	case string:
		for offset := 0; offset < len(typed); {
			position := strings.IndexByte(typed[offset:], '{')
			if position < 0 {
				break
			}
			position += offset
			var embedded any
			if json.NewDecoder(strings.NewReader(typed[position:])).Decode(&embedded) == nil && containsAuthorizedProposalSchemaHints(embedded) {
				return true
			}
			offset = position + 1
		}
	}
	return false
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

func writeChatModelResponse(writer http.ResponseWriter, content string, promptTokens, completionTokens int) {
	writer.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(writer).Encode(map[string]any{
		"model": "enterprise-contract-fixture",
		"choices": []any{map[string]any{
			"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": promptTokens, "completion_tokens": completionTokens},
	})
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

func waitForProductReady(t *testing.T, baseURL string, wait <-chan error, stopped *bool, stderr *synchronizedBuffer) {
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

func waitForTaskStatus(t *testing.T, product *runningEnterpriseProduct, taskID string, timeout time.Duration, statuses ...string) map[string]any {
	t.Helper()
	accepted := make(map[string]bool, len(statuses))
	for _, status := range statuses {
		accepted[status] = true
	}
	deadline := time.Now().Add(timeout)
	var latest map[string]any
	for time.Now().Before(deadline) {
		latest = product.request(t, http.MethodGet, "/api/agent/tasks/"+taskID, "", nil)
		if status, _ := latest["status"].(string); accepted[status] {
			return latest
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("task %s did not reach %v before timeout; latest=%#v", taskID, statuses, latest)
	return nil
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

func firstRecord(t *testing.T, page map[string]any) map[string]any {
	t.Helper()
	items := arrayValue(t, page, "items")
	if len(items) == 0 {
		t.Fatalf("record page is empty: %#v", page)
	}
	record, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("first record is not an object: %#v", items[0])
	}
	return record
}

func assertBusinessCitation(t *testing.T, result map[string]any, objectKey, recordID string) map[string]any {
	t.Helper()
	citations := arrayValue(t, result, "citations")
	if len(citations) != 1 {
		t.Fatalf("result citations = %#v, want exactly one", citations)
	}
	citation, ok := citations[0].(map[string]any)
	if !ok {
		t.Fatalf("result citation is not an object: %#v", citations[0])
	}
	id := stringValue(t, citation, "id")
	if businessCitationPattern.FindString(id) != id || stringValue(t, citation, "operation") != "query_records" || stringValue(t, citation, "object_key") != objectKey || stringValue(t, citation, "record_id") != recordID {
		t.Fatalf("citation is not bound to %s/%s: %#v", objectKey, recordID, citation)
	}
	return citation
}

func assertActionProposal(t *testing.T, proposal map[string]any, actionKey, objectKey, recordID string, expectedData map[string]any) {
	t.Helper()
	if proposal["status"] != "draft" || proposal["audited"] != true {
		t.Fatalf("proposal is not an audited draft: %#v", proposal)
	}
	binding := objectValue(t, objectValue(t, proposal, "proposed"), "action_binding")
	if binding["action_key"] != actionKey || binding["object_key"] != objectKey || binding["record_id"] != recordID || binding["guarded_write"] != true {
		t.Fatalf("proposal binding = %#v, want action=%q object=%q record=%q guarded_write=true", binding, actionKey, objectKey, recordID)
	}
	data := objectValue(t, binding, "data")
	if len(data) != len(expectedData) {
		t.Fatalf("proposal data = %#v, want exactly %#v", data, expectedData)
	}
	for key, want := range expectedData {
		if data[key] != want {
			t.Fatalf("proposal data %s = %#v, want %#v in %#v", key, data[key], want, data)
		}
	}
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
