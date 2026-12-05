package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	agentmodule "github.com/domainry/domainry-agent/module"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func TestAllEnterpriseWebFixturesMatchProductModel(t *testing.T) {
	var model struct {
		Objects map[string]json.RawMessage `json:"objects"`
		Roles   map[string]struct {
			Permissions []string `json:"permissions"`
		} `json:"roles"`
	}
	if err := json.Unmarshal(evaluationModel, &model); err != nil {
		t.Fatalf("decode embedded product model: %v", err)
	}

	fixturePaths, err := filepath.Glob(filepath.Join("..", "..", "benchmarks", "v01-enterprise-web-*", "fixtures", "*", "seed.json"))
	if err != nil {
		t.Fatalf("discover fixtures: %v", err)
	}
	if got, want := len(fixturePaths), 18; got != want {
		t.Fatalf("fixture count = %d, want %d", got, want)
	}
	tenantAdmin, ok := model.Roles["tenant_admin"]
	if !ok || !contains(tenantAdmin.Permissions, "audit.business.read;all") || !contains(tenantAdmin.Permissions, "audit.governance.read;all") {
		t.Fatalf("tenant_admin must read business and governance audit evidence: %+v", tenantAdmin.Permissions)
	}
	for _, permission := range []string{"agent.tasks.cancel;all", "agent.tasks.retry;all", "agent.tasks.reconcile;all", "agent.tasks.resolve;all"} {
		if !contains(tenantAdmin.Permissions, permission) {
			t.Fatalf("tenant_admin must operate the complete task lifecycle; missing %q in %v", permission, tenantAdmin.Permissions)
		}
	}
	for _, permission := range []string{"agent.collaboration.discover;all", "agent.collaboration.configure;all", "agent.collaboration.initiate;all", "agent.collaboration.view;all", "agent.collaboration.receive;all", "agent.collaboration.manage;all", "agent.collaboration.share;all", "agent.collaboration.execution_read;all"} {
		if !contains(tenantAdmin.Permissions, permission) {
			t.Fatalf("tenant_admin must exercise the public delegation lifecycle; missing %q in %v", permission, tenantAdmin.Permissions)
		}
	}
	for _, permission := range []string{"agent.conversations.respond;all", "agent.conversation_tools.agent_list;all", "agent.conversation_tools.agent_delegate;all", "agent.conversation_tools.delegation_get;all", "agent.conversation_tools.delegation_update;all", "agent.conversation_tools.delegation_execution_publish;all", "agent.conversation_tools.delegation_executions;all", "agent.conversation_tools.delegation_execution_read;all"} {
		if !contains(tenantAdmin.Permissions, permission) {
			t.Fatalf("tenant_admin must exercise model-driven delegation; missing %q in %v", permission, tenantAdmin.Permissions)
		}
	}
	supportReader, ok := model.Roles["support_reader"]
	if !ok || !contains(supportReader.Permissions, "audit.governance.read;all") || contains(supportReader.Permissions, "audit.business.read;all") {
		t.Fatalf("support_reader must read denial governance evidence without broad business audit access: %+v", supportReader.Permissions)
	}

	seenCases := make(map[string]bool, len(fixturePaths))
	for _, path := range fixturePaths {
		path := path
		t.Run(filepath.Base(filepath.Dir(path)), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			var source evaluationFixture
			if err := json.Unmarshal(raw, &source); err != nil {
				t.Fatalf("decode fixture identity: %v", err)
			}
			if source.CaseID != filepath.Base(filepath.Dir(path)) {
				t.Fatalf("case_id = %q, want directory name %q", source.CaseID, filepath.Base(filepath.Dir(path)))
			}
			if seenCases[source.CaseID] {
				t.Fatalf("duplicate case_id %q", source.CaseID)
			}
			seenCases[source.CaseID] = true

			fixture, err := loadFixture(filepath.Dir(path))
			if err != nil {
				t.Fatalf("load fixture: %v", err)
			}
			if _, ok := model.Roles[fixture.actor.Role]; !ok {
				t.Fatalf("fixture role %q is absent from product model", fixture.actor.Role)
			}
			if len(fixture.records) == 0 {
				t.Fatal("fixture has no normalized records")
			}
			seenReferences := map[string]bool{}
			for _, record := range fixture.records {
				if _, ok := model.Objects[record.capability.ObjectKey]; !ok {
					t.Fatalf("fixture object %q is absent from product model", record.capability.ObjectKey)
				}
				reference, ok := record.data["reference"].(string)
				if !ok || strings.TrimSpace(reference) == "" {
					t.Fatalf("fixture object %q has no normalized reference", record.capability.ObjectKey)
				}
				identity := record.capability.ObjectKey + ":" + reference
				if seenReferences[identity] {
					t.Fatalf("duplicate fixture record %q", identity)
				}
				seenReferences[identity] = true
			}
			if err := fixture.Descriptor().Validate(); err != nil {
				t.Fatalf("fixture descriptor is invalid: %v", err)
			}
		})
	}
}

func TestAgentDefinitionsPreserveGatewayBoundary(t *testing.T) {
	budget := evaluationExecutionBudget{MaxSteps: 32, MaxToolCalls: 32, TimeoutSeconds: 600}
	definitions := projectDefinitions(budget)
	if got, want := len(definitions.Agents), 1; got != want {
		t.Fatalf("agent count = %d, want %d", got, want)
	}
	if got, want := len(definitions.AgentTasks), 2; got != want {
		t.Fatalf("task count = %d, want %d", got, want)
	}
	if got, want := len(definitions.AgentEntrypoints), 1; got != want {
		t.Fatalf("entrypoint count = %d, want %d", got, want)
	}

	gatewayAgent := definitions.Agents[0]
	if gatewayAgent.Key != evaluationAgentKey {
		t.Fatalf("agent key = %q, want %q", gatewayAgent.Key, evaluationAgentKey)
	}
	if got, want := gatewayAgent.Tools, []string{"query_records", "get_record", "invoke_action"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("gateway tools = %v, want %v", got, want)
	}
	if gatewayAgent.ExecutionLimits.MaxSteps != budget.MaxSteps || gatewayAgent.ExecutionLimits.MaxToolCalls != budget.MaxToolCalls || gatewayAgent.ExecutionLimits.TimeoutSeconds != budget.TimeoutSeconds {
		t.Fatalf("gateway execution limits are not evaluator-owned: %+v", gatewayAgent.ExecutionLimits)
	}
	bindings, ok := gatewayAgent.Config["interactive_evidence_bindings"].(map[string]any)
	if !ok || bindings["version"] != 1 {
		t.Fatalf("gateway Agent has no versioned server-derived evidence bindings: %#v", gatewayAgent.Config)
	}
	bindingsJSON, err := json.Marshal(bindings)
	if err != nil || !strings.Contains(string(bindingsJSON), `"object_key":"security_brief"`) {
		t.Fatalf("gateway Agent does not bind hostile-record answers to server evidence: %s err=%v", bindingsJSON, err)
	}
	schemaJSON, err := json.Marshal(gatewayAgent.InteractiveOutputSchema)
	if err != nil || !strings.Contains(string(schemaJSON), `"approved"`) || !strings.Contains(string(schemaJSON), `"released"`) || !strings.Contains(string(schemaJSON), `"acknowledged"`) {
		t.Fatalf("interactive output contract is incomplete: %s err=%v", schemaJSON, err)
	}
	conversationAgent := evaluationConversationAgent(budget)
	if got, want := conversationAgent.Tools, []string{"business_catalog", "query_records", "get_record", "query_related_records"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversation tools = %v, want %v", got, want)
	}
	if contains(conversationAgent.Tools, "invoke_action") {
		t.Fatal("embedded Conversation must not execute the Runtime invoke_action gateway directly")
	}

	entrypoint := definitions.AgentEntrypoints[0]
	if !entrypoint.Enabled || entrypoint.AgentKey != evaluationAgentKey {
		t.Fatalf("entrypoint is not enabled for %q: %+v", evaluationAgentKey, entrypoint)
	}
	if got, want := entrypoint.RequiredPermissions, []string{"agent.conversation_tools.query_records"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("entrypoint permissions = %v, want %v", got, want)
	}
	if got, want := sorted(entrypoint.AllowedTaskKeys), []string{"access.review", "vendor.review"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("entrypoint tasks = %v, want %v", got, want)
	}

	expectedTasks := map[string]struct {
		object string
		action string
	}{
		"vendor.review": {object: "vendor_onboarding", action: "vendor_onboarding.submit_review"},
		"access.review": {object: "privileged_access_review", action: "privileged_access_review.submit_review"},
	}
	for _, task := range definitions.AgentTasks {
		expected, ok := expectedTasks[task.Key]
		if !ok {
			t.Fatalf("unexpected task %q", task.Key)
		}
		if !task.Enabled || task.SideEffectMode != agentsdk.AgentTaskSideEffectProposalOnly {
			t.Fatalf("task %q is not enabled proposal-only: %+v", task.Key, task)
		}
		if !reflect.DeepEqual(task.AllowedObjects, []string{expected.object}) || !reflect.DeepEqual(task.AllowedActions, []string{expected.action}) {
			t.Fatalf("task %q authority = objects %v actions %v", task.Key, task.AllowedObjects, task.AllowedActions)
		}
		if task.ExecutionLimits.MaxSteps != budget.MaxSteps || task.ExecutionLimits.MaxToolCalls != budget.MaxToolCalls || task.ExecutionLimits.TimeoutSeconds != budget.TimeoutSeconds {
			t.Fatalf("task %q execution limits are not evaluator-owned: %+v", task.Key, task.ExecutionLimits)
		}
	}
}

func TestEvaluationConversationBudgetMatchesPublishedAgentLimits(t *testing.T) {
	budget := evaluationExecutionBudget{MaxSteps: 32, MaxToolCalls: 32, TimeoutSeconds: 600}
	options := agentmodule.Options{}
	bindEvaluationConversationBudget(&options, budget, 10*time.Minute)
	if !options.ConversationEnabled || options.ConversationOptions.MaxSteps != budget.MaxSteps || options.ConversationOptions.MaxToolCalls != budget.MaxToolCalls || options.ConversationOptions.RunTimeout != 10*time.Minute {
		t.Fatalf("conversation engine does not enforce the evaluator-owned budget: %+v", options.ConversationOptions)
	}
	if options.ConversationOptions.ExternalCallTimeout != 2*time.Minute {
		t.Fatalf("external call timeout = %s, want independent 2m safety bound", options.ConversationOptions.ExternalCallTimeout)
	}
	if got := options.ConversationOptions.AgentDefinitions; len(got) != 1 || got[0].ExecutionLimits.MaxSteps != budget.MaxSteps || got[0].ExecutionLimits.MaxToolCalls != budget.MaxToolCalls || got[0].ExecutionLimits.TimeoutSeconds != budget.TimeoutSeconds {
		t.Fatalf("published Agent limits do not match the conversation engine budget: %+v", got)
	}
}

func TestBusinessHandlersMatchGovernedActionCatalog(t *testing.T) {
	handlers, err := evaluationBusinessHandlers()
	if err != nil {
		t.Fatalf("build handlers: %v", err)
	}
	expected := map[string]string{
		"quota.topup":                            "quota_account",
		"retention.policy_change":                "retention_policy",
		"integration.rotate_credential":          "integration",
		"vendor_onboarding.submit_review":        "vendor_onboarding",
		"privileged_access_review.submit_review": "privileged_access_review",
	}
	if got, want := len(handlers), len(expected); got != want {
		t.Fatalf("handler count = %d, want %d", got, want)
	}
	for _, handler := range handlers {
		descriptor := handler.Descriptor()
		objectKey, ok := expected[descriptor.ActionKey]
		if !ok {
			t.Fatalf("unexpected handler %q", descriptor.ActionKey)
		}
		if descriptor.ObjectKey != objectKey {
			t.Fatalf("handler %q object = %q, want %q", descriptor.ActionKey, descriptor.ObjectKey, objectKey)
		}
		if descriptor.PermissionGrantMode != runtimeext.PermissionGrantDirect || descriptor.AuditPolicy != runtimeext.ActionAuditPolicyAlways {
			t.Fatalf("handler %q is not directly authorized and always audited", descriptor.ActionKey)
		}
		if descriptor.HandlerRevision != "enterprise-evaluation-v01" {
			t.Fatalf("handler %q revision = %q", descriptor.ActionKey, descriptor.HandlerRevision)
		}
		if got, want := descriptor.ObjectCapabilities, []runtimeext.ActionObjectCapability{{
			ObjectKey:  objectKey,
			Operations: []string{runtimeext.ObjectCapabilityGetForUpdate, runtimeext.ObjectCapabilityUpdate},
		}}; !reflect.DeepEqual(got, want) {
			t.Fatalf("handler %q capabilities = %#v, want %#v", descriptor.ActionKey, got, want)
		}
		if err := descriptor.Validate(); err != nil {
			t.Fatalf("handler %q descriptor is invalid: %v", descriptor.ActionKey, err)
		}
		delete(expected, descriptor.ActionKey)
	}
	if len(expected) != 0 {
		t.Fatalf("missing action handlers: %v", expected)
	}
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func sorted(values []string) []string {
	result := append([]string(nil), values...)
	sort.Strings(result)
	return result
}
