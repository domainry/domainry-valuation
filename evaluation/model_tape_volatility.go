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
	modelTapeRuntimeIDPattern = regexp.MustCompile(`\b(?:ws|company|user|rec|conv|crun|irun|trun|msg|business|proposal)_[0-9a-f]{16,64}\b`)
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
	// kind/size/hash provenance tuple. The hash changes when its run-local
	// locator payload changes, even though the referenced business outcome is
	// the same. Require the adjacent payload_bytes field so a business field
	// named payload_sha256 outside this provenance tuple remains strict.
	modelTapeSummaryReferencePattern = regexp.MustCompile(`payload_bytes[^0-9A-Za-z]{1,16}[0-9]+[^A-Za-z]{1,64}payload_sha256[^0-9A-Za-z]{1,16}([0-9a-f]{64})`)
)

type modelTapeVolatileBinding struct {
	Marker string
	Value  string
}

type modelTapeVolatileBindings struct {
	values []modelTapeVolatileBinding
}

type modelTapeVolatileCandidate struct {
	start int
	end   int
	kind  string
	value string
}

// normalizeModelTapeRequest replaces only run-local values with request-local
// markers. Bindings are scoped to one provider exchange so overlapping Agent
// requests remain order-independent and a replayed response can be mapped back
// to the fresh product instance that issued the matching request.
func normalizeModelTapeRequest(value []byte) ([]byte, modelTapeVolatileBindings, error) {
	if bytes.Contains(value, []byte(modelTapeVolatileMarkerPrefix)) {
		return nil, modelTapeVolatileBindings{}, fmt.Errorf("evaluation model request contains a reserved volatility marker")
	}
	candidates := modelTapeVolatileCandidates(value)
	if len(candidates) == 0 {
		return append([]byte(nil), value...), modelTapeVolatileBindings{}, nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].start != candidates[j].start {
			return candidates[i].start < candidates[j].start
		}
		return candidates[i].end > candidates[j].end
	})
	counters := map[string]int{}
	markers := map[string]string{}
	bindings := modelTapeVolatileBindings{}
	for _, candidate := range candidates {
		if _, exists := markers[candidate.value]; exists {
			continue
		}
		counters[candidate.kind]++
		marker := modelTapeVolatileMarkerPrefix + strings.ToUpper(candidate.kind) + "_" + strconv.Itoa(counters[candidate.kind]) + "}"
		markers[candidate.value] = marker
		bindings.values = append(bindings.values, modelTapeVolatileBinding{Marker: marker, Value: candidate.value})
	}
	return bindings.normalizeKnown(value), bindings, nil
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
	addTaskRecordTimestampCandidates(&candidates, value)
	return candidates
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
	needle := []byte(exact)
	for offset := 0; offset < len(value); {
		index := bytes.Index(value[offset:], needle)
		if index < 0 {
			return
		}
		start := offset + index
		end := start + len(needle)
		*candidates = append(*candidates, modelTapeVolatileCandidate{start: start, end: end, kind: kind, value: exact})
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
