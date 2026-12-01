package evaluation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const modelTapeVolatileMarkerPrefix = "${DOMAINRY_EVALUATION_VOLATILE_V1_"

var (
	modelTapeRuntimeIDPattern = regexp.MustCompile(`\b(?:ws|company|user|rec|conv|crun|irun|trun|msg|business|proposal|agent|delegation|cint|task|summary)_[0-9a-f]{16,64}\b`)
	modelTapeRuntimePattern   = regexp.MustCompile(`\bruntime-[A-Za-z0-9._-]+-[0-9]{2,5}\b`)
	modelTapeSourcePattern    = regexp.MustCompile(`\bruntime-business-v[0-9]+:[0-9a-f]{64}\b`)
	modelTapeProofPattern     = regexp.MustCompile(`\b[0-9]+:[0-9a-f]{64}:[0-9a-f]{64}\b`)
	modelTapeHashFieldPattern = regexp.MustCompile(`(?:context_revision|authorization_revision|policy_revision|scope_sha256|version)[^0-9A-Za-z]{1,16}([0-9a-f]{64})`)
	modelTapeTimeFieldPattern = regexp.MustCompile(`version[^0-9A-Za-z]{1,16}([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]+)?Z)`)
	// A tool result reference is generated from the current conversation, run,
	// call and result payload. Its sha256 therefore changes together with the
	// run-local IDs even when the business result is identical. Require the
	// exact reference-object shape so an ordinary business sha256 remains part
	// of the strict replay contract.
	modelTapeResultReferencePattern = regexp.MustCompile(`(?:"(?:result_reference|reference)"|\\"(?:result_reference|reference)\\")\s*:\s*\{[^{}]{0,1000}?(?:"conversation_id"|\\"conversation_id\\")[^{}]{0,512}?(?:"run_id"|\\"run_id\\")[^{}]{0,512}?(?:"sha256"|\\"sha256\\")\s*:\s*(?:"|\\")([0-9a-f]{64})`)
	// Conversation compaction replaces private reference payloads with a
	// kind/size/hash provenance tuple. The structured input calls the digest
	// payload_sha256, while the model-authored durable summary may compact the
	// same proven tuple to sha256. The hash changes when its run-local locator
	// payload changes even though the referenced business outcome is the same.
	// Require the adjacent payload_bytes field so an ordinary business sha256
	// or payload_sha256 outside this provenance tuple remains strict.
	modelTapeSummaryReferencePattern        = regexp.MustCompile(`payload_bytes[^0-9A-Za-z]{1,16}[0-9]+[^A-Za-z]{1,64}(?:payload_sha256|sha256)[^0-9A-Za-z]{1,16}([0-9a-f]{64})`)
	modelTapeSummaryReferenceReversePattern = regexp.MustCompile(`(?:payload_sha256|sha256)[^0-9A-Za-z]{1,16}([0-9a-f]{64})[^A-Za-z]{1,64}payload_bytes[^0-9A-Za-z]{1,16}[0-9]+`)
)

type modelTapeVolatileBinding struct {
	Marker string
	Value  string
}

type modelTapeVolatileBindings struct {
	values []modelTapeVolatileBinding
}

type modelTapeVolatileCandidate struct {
	start    int
	end      int
	kind     string
	value    string
	collapse bool
}

// normalizeModelTapeRequest replaces only run-local values with request-local
// markers. Bindings are scoped to one provider exchange so overlapping Agent
// requests remain order-independent and a replayed response can be mapped back
// to the fresh product instance that issued the matching request.
func normalizeModelTapeRequest(value []byte) ([]byte, modelTapeVolatileBindings, error) {
	if bytes.Contains(value, []byte(modelTapeVolatileMarkerPrefix)) {
		return nil, modelTapeVolatileBindings{}, fmt.Errorf("evaluation model request contains a reserved volatility marker")
	}
	canonical, err := canonicalizeAgentListItems(value)
	if err != nil {
		return nil, modelTapeVolatileBindings{}, err
	}
	candidates := modelTapeVolatileCandidates(canonical)
	if len(candidates) == 0 {
		return canonical, modelTapeVolatileBindings{}, nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].start != candidates[j].start {
			return candidates[i].start < candidates[j].start
		}
		return candidates[i].end > candidates[j].end
	})
	counters := map[string]int{}
	markers := map[string]string{}
	collapsedMarkers := map[string]string{}
	bindings := modelTapeVolatileBindings{}
	for _, candidate := range candidates {
		if _, exists := markers[candidate.value]; exists {
			continue
		}
		marker := ""
		if candidate.collapse {
			marker = collapsedMarkers[candidate.kind]
		}
		if marker == "" {
			counters[candidate.kind]++
			marker = modelTapeVolatileMarkerPrefix + strings.ToUpper(candidate.kind) + "_" + strconv.Itoa(counters[candidate.kind]) + "}"
			if candidate.collapse {
				collapsedMarkers[candidate.kind] = marker
			}
		}
		markers[candidate.value] = marker
		bindings.values = append(bindings.values, modelTapeVolatileBinding{Marker: marker, Value: candidate.value})
	}
	return bindings.normalizeKnown(canonical), bindings, nil
}

// agent_list exposes one ranked availability array and the matching public
// directory entries. Older products emitted the directory in storage order,
// so concurrent fixture registration could permute items even though the
// ranked candidates, recommendation and every public fact were identical.
// Canonicalize only an exact completed agent_list envelope by its authoritative
// availability order. Array order everywhere else remains part of the strict
// replay contract.
func canonicalizeAgentListItems(value []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var request map[string]any
	if decoder.Decode(&request) != nil || request == nil {
		return append([]byte(nil), value...), nil
	}
	messages, _ := request["messages"].([]any)
	changed := false
	for _, rawMessage := range messages {
		message, _ := rawMessage.(map[string]any)
		if message["role"] != "tool" {
			continue
		}
		contentText, _ := message["content"].(string)
		if contentText == "" {
			continue
		}
		contentDecoder := json.NewDecoder(strings.NewReader(contentText))
		contentDecoder.UseNumber()
		var result map[string]any
		if contentDecoder.Decode(&result) != nil || result["status"] != "completed" {
			continue
		}
		content, _ := result["content"].(map[string]any)
		_, completeOK := content["complete"].(bool)
		_, historyOK := content["history_complete"].(bool)
		_, basisOK := content["basis"].(string)
		_, recommendationOK := content["recommended_agent_id"].(string)
		availability, availabilityOK := content["availability"].([]any)
		items, itemsOK := content["items"].([]any)
		_, catalogOK := content["model_catalog"].([]any)
		if !completeOK || !historyOK || !basisOK || !recommendationOK || !availabilityOK || !itemsOK || !catalogOK || len(availability) == 0 || len(availability) != len(items) {
			continue
		}
		positions := make(map[string]int, len(availability))
		valid := true
		for index, rawAvailability := range availability {
			entry, _ := rawAvailability.(map[string]any)
			agentID, _ := entry["agent_id"].(string)
			if agentID == "" {
				valid = false
				break
			}
			if _, exists := positions[agentID]; exists {
				valid = false
				break
			}
			positions[agentID] = index
		}
		ordered := make([]any, len(items))
		seen := make(map[string]bool, len(items))
		for _, rawItem := range items {
			entry, _ := rawItem.(map[string]any)
			agentID, _ := entry["id"].(string)
			position, exists := positions[agentID]
			if !valid || !exists || seen[agentID] {
				valid = false
				break
			}
			seen[agentID] = true
			ordered[position] = rawItem
		}
		if !valid || len(seen) != len(items) {
			continue
		}
		content["items"] = ordered
		result["content"] = content
		encodedContent, err := json.Marshal(result)
		if err != nil {
			return nil, fmt.Errorf("canonicalize agent_list result: %w", err)
		}
		message["content"] = string(encodedContent)
		changed = true
	}
	if !changed {
		return append([]byte(nil), value...), nil
	}
	canonical, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("canonicalize agent_list request: %w", err)
	}
	return canonical, nil
}

func modelTapeVolatileCandidates(value []byte) []modelTapeVolatileCandidate {
	candidates := []modelTapeVolatileCandidate{}
	addMatches := func(pattern *regexp.Regexp, kind func(string) string) {
		for _, bounds := range pattern.FindAllIndex(value, -1) {
			raw := string(value[bounds[0]:bounds[1]])
			candidates = append(candidates, modelTapeVolatileCandidate{start: bounds[0], end: bounds[1], kind: kind(raw), value: raw})
		}
	}
	addMatches(modelTapeRuntimeIDPattern, func(value string) string {
		prefix, _, _ := strings.Cut(value, "_")
		return prefix
	})
	addMatches(modelTapeRuntimePattern, func(string) string { return "runtime" })
	addMatches(modelTapeSourcePattern, func(string) string { return "source" })
	addMatches(modelTapeProofPattern, func(string) string { return "proof" })
	addCapturedModelTapeValues(&candidates, value, modelTapeHashFieldPattern, "revision")
	addCapturedModelTapeValues(&candidates, value, modelTapeTimeFieldPattern, "record_version")
	addCapturedModelTapeValues(&candidates, value, modelTapeResultReferencePattern, "result_reference")
	addCapturedModelTapeValues(&candidates, value, modelTapeSummaryReferencePattern, "summary_reference")
	addCapturedModelTapeValues(&candidates, value, modelTapeSummaryReferenceReversePattern, "summary_reference")
	addTaskRecordTimestampCandidates(&candidates, value)
	addAgentListRuntimeCandidates(&candidates, value)
	addDelegationRuntimeCandidates(&candidates, value)
	return candidates
}

// agent_list reports a point-in-time availability snapshot and the configured
// peer records that produced it. Fresh product instances necessarily assign
// new peer timestamps, and the evaluator's per-attempt model proxy gives the
// product a new derived model fingerprint. Normalize those values only inside
// the exact agent_list result envelope; ordinary business timestamps and
// fingerprints remain part of the strict replay contract.
func addAgentListRuntimeCandidates(candidates *[]modelTapeVolatileCandidate, value []byte) {
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var request map[string]any
	if decoder.Decode(&request) != nil || request == nil {
		return
	}
	messages, _ := request["messages"].([]any)
	values := map[string]map[string]bool{
		"agent_checked_at":        {},
		"agent_created_at":        {},
		"agent_updated_at":        {},
		"agent_model_fingerprint": {},
	}
	for _, rawMessage := range messages {
		message, _ := rawMessage.(map[string]any)
		if message["role"] != "tool" {
			continue
		}
		contentText, _ := message["content"].(string)
		if contentText == "" {
			continue
		}
		contentDecoder := json.NewDecoder(strings.NewReader(contentText))
		contentDecoder.UseNumber()
		var result map[string]any
		if contentDecoder.Decode(&result) != nil || result["status"] != "completed" {
			continue
		}
		content, _ := result["content"].(map[string]any)
		_, completeOK := content["complete"].(bool)
		_, historyOK := content["history_complete"].(bool)
		_, basisOK := content["basis"].(string)
		_, recommendationOK := content["recommended_agent_id"].(string)
		availability, availabilityOK := content["availability"].([]any)
		items, itemsOK := content["items"].([]any)
		catalog, catalogOK := content["model_catalog"].([]any)
		if !completeOK || !historyOK || !basisOK || !recommendationOK || !availabilityOK || !itemsOK || !catalogOK {
			continue
		}
		for _, rawAvailability := range availability {
			entry, _ := rawAvailability.(map[string]any)
			if _, ok := entry["agent_id"].(string); !ok {
				continue
			}
			collectModelTapeTimestamp(entry, "checked_at", "agent_checked_at", values)
		}
		for _, rawItem := range items {
			entry, _ := rawItem.(map[string]any)
			agentID, _ := entry["id"].(string)
			if !exactModelTapeRuntimeID(agentID, "agent") {
				continue
			}
			collectModelTapeTimestamp(entry, "created_at", "agent_created_at", values)
			collectModelTapeTimestamp(entry, "updated_at", "agent_updated_at", values)
		}
		for _, rawModel := range catalog {
			entry, _ := rawModel.(map[string]any)
			identity, _ := entry["identity"].(map[string]any)
			provider, providerOK := identity["provider"].(string)
			protocol, protocolOK := identity["protocol"].(string)
			model, modelOK := identity["model"].(string)
			fingerprint, fingerprintOK := identity["fingerprint"].(string)
			if providerOK && protocolOK && modelOK && fingerprintOK && provider != "" && protocol != "" && model != "" && sha256Text.MatchString(fingerprint) {
				values["agent_model_fingerprint"][fingerprint] = true
			}
		}
	}
	for _, kind := range []string{"agent_checked_at", "agent_created_at", "agent_updated_at", "agent_model_fingerprint"} {
		ordered := make([]string, 0, len(values[kind]))
		for runtimeValue := range values[kind] {
			ordered = append(ordered, runtimeValue)
		}
		sort.Strings(ordered)
		for _, runtimeValue := range ordered {
			addExactModelTapeValues(candidates, value, runtimeValue, kind)
		}
	}
}

// agent_delegate and delegation_get return the persisted collaboration control
// plane. Its task/delegation identifiers, storage timestamps and model
// fingerprint are generated by the fresh product instance and evaluator-owned
// model proxy. Normalize only those fields inside an exact delegation envelope;
// similarly named business fields outside that envelope remain strict.
func addDelegationRuntimeCandidates(candidates *[]modelTapeVolatileCandidate, value []byte) {
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var request map[string]any
	if decoder.Decode(&request) != nil || request == nil {
		return
	}
	messages, _ := request["messages"].([]any)
	values := map[string]map[string]bool{
		"delegation_timestamp":         {},
		"delegation_model_fingerprint": {},
	}
	for _, rawMessage := range messages {
		message, _ := rawMessage.(map[string]any)
		if message["role"] != "tool" {
			continue
		}
		contentText, _ := message["content"].(string)
		if contentText == "" {
			continue
		}
		contentDecoder := json.NewDecoder(strings.NewReader(contentText))
		contentDecoder.UseNumber()
		var result map[string]any
		if contentDecoder.Decode(&result) != nil || result["status"] != "completed" {
			continue
		}
		// agent_delegate includes completion=accepted. delegation_get returns
		// the same resource envelope without a completion field. Reject every
		// other completion value so a generic business result cannot opt into
		// Runtime-metadata normalization merely by resembling a delegation.
		if completion, exists := result["completion"]; exists && completion != "accepted" {
			continue
		}
		content, _ := result["content"].(map[string]any)
		delegationID, delegationOK := content["id"].(string)
		resourceID, resourceOK := result["resource_id"].(string)
		taskID, taskOK := content["task_id"].(string)
		assignments, assignmentsOK := content["assignments"].([]any)
		task, taskObjectOK := content["task"].(map[string]any)
		model, modelOK := content["model"].(map[string]any)
		if !delegationOK || !resourceOK || delegationID != resourceID || !exactModelTapeRuntimeID(delegationID, "delegation") || !taskOK || !exactModelTapeRuntimeID(taskID, "task") || !assignmentsOK || !taskObjectOK || !modelOK {
			continue
		}
		storedTaskID, _ := task["id"].(string)
		if storedTaskID != taskID {
			continue
		}
		collectModelTapeTimestamp(content, "created_at", "delegation_timestamp", values)
		collectModelTapeTimestamp(content, "updated_at", "delegation_timestamp", values)
		for _, rawAssignment := range assignments {
			assignment, _ := rawAssignment.(map[string]any)
			assignmentTaskID, _ := assignment["task_id"].(string)
			if assignmentTaskID == taskID {
				collectModelTapeTimestamp(assignment, "created_at", "delegation_timestamp", values)
			}
		}
		goal, _ := task["goal_progress"].(map[string]any)
		collectModelTapeTimestamp(goal, "updated_at", "delegation_timestamp", values)
		usage, _ := content["work_usage"].(map[string]any)
		collectModelTapeTimestamp(usage, "started_at", "delegation_timestamp", values)
		identity, _ := model["identity"].(map[string]any)
		provider, providerOK := identity["provider"].(string)
		protocol, protocolOK := identity["protocol"].(string)
		modelName, modelNameOK := identity["model"].(string)
		fingerprint, fingerprintOK := identity["fingerprint"].(string)
		if providerOK && protocolOK && modelNameOK && fingerprintOK && provider != "" && protocol != "" && modelName != "" && sha256Text.MatchString(fingerprint) {
			values["delegation_model_fingerprint"][fingerprint] = true
		}
	}
	for _, kind := range []string{"delegation_timestamp", "delegation_model_fingerprint"} {
		ordered := make([]string, 0, len(values[kind]))
		for runtimeValue := range values[kind] {
			ordered = append(ordered, runtimeValue)
		}
		sort.Strings(ordered)
		for _, runtimeValue := range ordered {
			if kind == "delegation_timestamp" {
				addCollapsedExactModelTapeValues(candidates, value, runtimeValue, kind)
			} else {
				addExactModelTapeValues(candidates, value, runtimeValue, kind)
			}
		}
	}
}

func collectModelTapeTimestamp(entry map[string]any, field, kind string, values map[string]map[string]bool) {
	timestamp, ok := entry[field].(string)
	if !ok {
		return
	}
	if _, err := time.Parse(time.RFC3339Nano, timestamp); err == nil {
		values[kind][timestamp] = true
	}
}

// Task read tools return Runtime row envelopes directly instead of the
// conversation-tool wrapper. Fresh fixtures give those rows new storage
// timestamps on every run. Normalize only timestamps on a tool-result object
// that carries both a Runtime workspace ID and Runtime record ID; ordinary
// business timestamps remain part of the strict replay contract.
func addTaskRecordTimestampCandidates(candidates *[]modelTapeVolatileCandidate, value []byte) {
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var request map[string]any
	if decoder.Decode(&request) != nil || request == nil {
		return
	}
	messages, _ := request["messages"].([]any)
	values := map[string]map[string]bool{"record_created_at": {}, "record_updated_at": {}}
	for _, rawMessage := range messages {
		message, _ := rawMessage.(map[string]any)
		if message["role"] != "tool" {
			continue
		}
		content, _ := message["content"].(string)
		if content == "" {
			continue
		}
		contentDecoder := json.NewDecoder(strings.NewReader(content))
		contentDecoder.UseNumber()
		var result any
		if contentDecoder.Decode(&result) != nil {
			continue
		}
		collectTaskRecordTimestamps(result, values)
	}
	for _, kind := range []string{"record_created_at", "record_updated_at"} {
		ordered := make([]string, 0, len(values[kind]))
		for timestamp := range values[kind] {
			ordered = append(ordered, timestamp)
		}
		sort.Strings(ordered)
		for _, timestamp := range ordered {
			addExactModelTapeValues(candidates, value, timestamp, kind)
		}
	}
}

func collectTaskRecordTimestamps(value any, values map[string]map[string]bool) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			collectTaskRecordTimestamps(item, values)
		}
	case map[string]any:
		workspaceID, workspaceOK := typed["workspace_id"].(string)
		recordID, recordOK := typed["record_id"].(string)
		if workspaceOK && recordOK && exactModelTapeRuntimeID(workspaceID, "ws") && exactModelTapeRuntimeID(recordID, "rec") {
			for field, kind := range map[string]string{"created_at": "record_created_at", "updated_at": "record_updated_at"} {
				timestamp, ok := typed[field].(string)
				if !ok {
					continue
				}
				if _, err := time.Parse(time.RFC3339Nano, timestamp); err == nil {
					values[kind][timestamp] = true
				}
			}
		}
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			collectTaskRecordTimestamps(typed[key], values)
		}
	}
}

func exactModelTapeRuntimeID(value, prefix string) bool {
	bounds := modelTapeRuntimeIDPattern.FindStringIndex(value)
	return bounds != nil && bounds[0] == 0 && bounds[1] == len(value) && strings.HasPrefix(value, prefix+"_")
}

func addExactModelTapeValues(candidates *[]modelTapeVolatileCandidate, value []byte, exact, kind string) {
	addModelTapeExactValues(candidates, value, exact, kind, false)
}

func addCollapsedExactModelTapeValues(candidates *[]modelTapeVolatileCandidate, value []byte, exact, kind string) {
	addModelTapeExactValues(candidates, value, exact, kind, true)
}

func addModelTapeExactValues(candidates *[]modelTapeVolatileCandidate, value []byte, exact, kind string, collapse bool) {
	needle := []byte(exact)
	for offset := 0; offset < len(value); {
		index := bytes.Index(value[offset:], needle)
		if index < 0 {
			return
		}
		start := offset + index
		end := start + len(needle)
		*candidates = append(*candidates, modelTapeVolatileCandidate{start: start, end: end, kind: kind, value: exact, collapse: collapse})
		offset = end
	}
}

func addCapturedModelTapeValues(candidates *[]modelTapeVolatileCandidate, value []byte, pattern *regexp.Regexp, kind string) {
	for _, bounds := range pattern.FindAllSubmatchIndex(value, -1) {
		if len(bounds) < 4 || bounds[2] < 0 || bounds[3] <= bounds[2] {
			continue
		}
		*candidates = append(*candidates, modelTapeVolatileCandidate{start: bounds[2], end: bounds[3], kind: kind, value: string(value[bounds[2]:bounds[3]])})
	}
}

func (bindings modelTapeVolatileBindings) normalizeKnown(value []byte) []byte {
	out := append([]byte(nil), value...)
	replacements := append([]modelTapeVolatileBinding(nil), bindings.values...)
	sort.SliceStable(replacements, func(i, j int) bool { return len(replacements[i].Value) > len(replacements[j].Value) })
	for _, binding := range replacements {
		out = bytes.ReplaceAll(out, []byte(binding.Value), []byte(binding.Marker))
	}
	return out
}

func (bindings modelTapeVolatileBindings) denormalize(value []byte) []byte {
	out := append([]byte(nil), value...)
	for _, binding := range bindings.values {
		out = bytes.ReplaceAll(out, []byte(binding.Marker), []byte(binding.Value))
	}
	return out
}
