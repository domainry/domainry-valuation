package evaluation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type chatCompletionSSEFrame struct {
	lines        []string
	dataLine     int
	payload      map[string]any
	payloadDirty bool
}

type chatCompletionSSEFragment struct {
	frame, choice, tool int
	field               string
	legacyFunction      bool
}

// normalizeChatCompletionSSE reconstructs logical Chat Completions delta
// strings before applying run-local bindings. Providers may split an opaque
// record ID or proof across many SSE frames; byte replacement cannot see such
// values. Modified streams are canonicalized by placing the complete logical
// string in its first delta and emptying the remaining deltas, which preserves
// the value seen by a conforming stream consumer while keeping each marker
// contiguous for replay remapping.
func normalizeChatCompletionSSE(value []byte, bindings modelTapeVolatileBindings) ([]byte, error) {
	if !bytes.Contains(value, []byte("data:")) {
		return append([]byte(nil), value...), nil
	}
	normalizedNewlines := strings.ReplaceAll(string(value), "\r\n", "\n")
	blocks := strings.Split(normalizedNewlines, "\n\n")
	frames := make([]chatCompletionSSEFrame, len(blocks))
	groups := map[string][]chatCompletionSSEFragment{}
	groupOrder := []string{}
	for blockIndex, block := range blocks {
		frames[blockIndex] = chatCompletionSSEFrame{lines: strings.Split(block, "\n"), dataLine: -1}
		for lineIndex, line := range frames[blockIndex].lines {
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			if frames[blockIndex].dataLine >= 0 {
				return nil, fmt.Errorf("provider Chat Completions SSE event has multiple data lines")
			}
			frames[blockIndex].dataLine = lineIndex
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "" || data == "[DONE]" {
				continue
			}
			decoder := json.NewDecoder(strings.NewReader(data))
			decoder.UseNumber()
			if err := decoder.Decode(&frames[blockIndex].payload); err != nil {
				return nil, fmt.Errorf("decode provider Chat Completions SSE frame: %w", err)
			}
			if frames[blockIndex].payload == nil {
				return nil, fmt.Errorf("provider Chat Completions SSE frame is not an object")
			}
			collectChatCompletionSSEFragments(frames[blockIndex].payload, blockIndex, groups, &groupOrder)
		}
	}
	changed := false
	for _, key := range groupOrder {
		fragments := groups[key]
		var combined strings.Builder
		for _, fragment := range fragments {
			part, ok := chatCompletionSSEFragmentValue(frames, fragment)
			if !ok {
				return nil, fmt.Errorf("provider Chat Completions SSE delta changed while normalizing")
			}
			combined.WriteString(part)
		}
		raw := combined.String()
		normalized := string(bindings.normalizeKnown([]byte(raw)))
		if normalized == raw {
			continue
		}
		for index, fragment := range fragments {
			part := ""
			if index == 0 {
				part = normalized
			}
			if !setChatCompletionSSEFragmentValue(frames, fragment, part) {
				return nil, fmt.Errorf("provider Chat Completions SSE delta changed while rewriting")
			}
			frames[fragment.frame].payloadDirty = true
		}
		changed = true
	}
	if !changed {
		return append([]byte(nil), value...), nil
	}
	for index := range frames {
		frame := &frames[index]
		if !frame.payloadDirty {
			continue
		}
		encoded, err := json.Marshal(frame.payload)
		if err != nil {
			return nil, fmt.Errorf("encode normalized Chat Completions SSE frame: %w", err)
		}
		frame.lines[frame.dataLine] = "data: " + string(encoded)
	}
	for index, frame := range frames {
		blocks[index] = strings.Join(frame.lines, "\n")
	}
	return []byte(strings.Join(blocks, "\n\n")), nil
}

func collectChatCompletionSSEFragments(payload map[string]any, frame int, groups map[string][]chatCompletionSSEFragment, order *[]string) {
	choices, _ := payload["choices"].([]any)
	for choicePosition, rawChoice := range choices {
		choice, _ := rawChoice.(map[string]any)
		delta, _ := choice["delta"].(map[string]any)
		if delta == nil {
			continue
		}
		choiceIndex := jsonIntegerOrDefault(choice["index"], choicePosition)
		for _, field := range []string{"content", "reasoning_content"} {
			if _, ok := delta[field].(string); ok {
				appendChatCompletionSSEFragment(groups, order, fmt.Sprintf("choice:%d:%s", choiceIndex, field), chatCompletionSSEFragment{frame: frame, choice: choicePosition, tool: -1, field: field})
			}
		}
		toolCalls, _ := delta["tool_calls"].([]any)
		for toolPosition, rawTool := range toolCalls {
			tool, _ := rawTool.(map[string]any)
			function, _ := tool["function"].(map[string]any)
			if _, ok := function["arguments"].(string); !ok {
				continue
			}
			toolIndex := jsonIntegerOrDefault(tool["index"], toolPosition)
			appendChatCompletionSSEFragment(groups, order, fmt.Sprintf("choice:%d:tool:%d:arguments", choiceIndex, toolIndex), chatCompletionSSEFragment{frame: frame, choice: choicePosition, tool: toolPosition, field: "arguments"})
		}
		if function, ok := delta["function_call"].(map[string]any); ok {
			if _, ok = function["arguments"].(string); ok {
				appendChatCompletionSSEFragment(groups, order, fmt.Sprintf("choice:%d:function_call:arguments", choiceIndex), chatCompletionSSEFragment{frame: frame, choice: choicePosition, tool: -1, field: "arguments", legacyFunction: true})
			}
		}
	}
}

func appendChatCompletionSSEFragment(groups map[string][]chatCompletionSSEFragment, order *[]string, key string, fragment chatCompletionSSEFragment) {
	if _, exists := groups[key]; !exists {
		*order = append(*order, key)
	}
	groups[key] = append(groups[key], fragment)
}

func jsonIntegerOrDefault(value any, fallback int) int {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Int64()
		if err == nil && parsed >= 0 {
			return int(parsed)
		}
	case float64:
		if typed >= 0 && typed == float64(int(typed)) {
			return int(typed)
		}
	}
	return fallback
}

func chatCompletionSSEFragmentValue(frames []chatCompletionSSEFrame, fragment chatCompletionSSEFragment) (string, bool) {
	field, ok := chatCompletionSSEFragmentFields(frames, fragment)
	if !ok {
		return "", false
	}
	value, ok := field[fragment.field].(string)
	return value, ok
}

func setChatCompletionSSEFragmentValue(frames []chatCompletionSSEFrame, fragment chatCompletionSSEFragment, value string) bool {
	field, ok := chatCompletionSSEFragmentFields(frames, fragment)
	if !ok {
		return false
	}
	field[fragment.field] = value
	return true
}

func chatCompletionSSEFragmentFields(frames []chatCompletionSSEFrame, fragment chatCompletionSSEFragment) (map[string]any, bool) {
	if fragment.frame < 0 || fragment.frame >= len(frames) {
		return nil, false
	}
	choices, ok := frames[fragment.frame].payload["choices"].([]any)
	if !ok || fragment.choice < 0 || fragment.choice >= len(choices) {
		return nil, false
	}
	choice, ok := choices[fragment.choice].(map[string]any)
	if !ok {
		return nil, false
	}
	delta, ok := choice["delta"].(map[string]any)
	if !ok {
		return nil, false
	}
	if fragment.legacyFunction {
		field, ok := delta["function_call"].(map[string]any)
		return field, ok
	}
	if fragment.tool < 0 {
		return delta, true
	}
	toolCalls, ok := delta["tool_calls"].([]any)
	if !ok || fragment.tool >= len(toolCalls) {
		return nil, false
	}
	tool, ok := toolCalls[fragment.tool].(map[string]any)
	if !ok {
		return nil, false
	}
	field, ok := tool["function"].(map[string]any)
	return field, ok
}
