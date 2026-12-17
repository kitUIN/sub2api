package service

import (
	"slices"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/tidwall/gjson"
)

var codexOfficialBasePromptPrefixes = []string{
	"You are Codex",
	"You are GPT-5.1 running in the Codex CLI",
	"You are GPT-5.2 running in the Codex CLI",
}

// isCodexOfficialBasePrompt reports whether text begins with an official Codex base prompt.
func isCodexOfficialBasePrompt(text string) bool {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range codexOfficialBasePromptPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// Tool declarations and configuration updates can precede the developer
// prefix. Keep them in place when looking for or inserting instructions.
func isCodexPrefixMetadata(kind any) bool {
	return kind == openAIAdditionalToolsItemType || kind == responsesConfigurationUpdate
}

// codexInputHasOfficialBasePrompt reports whether the leading developer prefix
// already contains an official Codex base prompt.
func codexInputHasOfficialBasePrompt(body []byte) bool {
	found := false
	parseRawJSONView(body).Get("input").ForEach(func(_, item gjson.Result) bool {
		if isCodexPrefixMetadata(item.Get("type").String()) {
			return true
		}
		if item.Get("role").String() != "developer" {
			return false
		}
		found = isCodexOfficialBasePrompt(codexRawInstructionText(item))
		return !found
	})
	return found
}

// A later developer message is part of the historical conversation, not a
// project-wide instruction. Keep turn-specific overrides out of that prefix.
func codexInputInstructionContext(input []any, checkTurn bool) (hasBase, laterGuidance bool) {
	leading := true
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		if isCodexPrefixMetadata(item["type"]) {
			continue
		}
		if item["role"] != "developer" {
			if !checkTurn {
				break
			}
			leading = false
			continue
		}
		if !leading {
			return hasBase, true
		}
		var text string
		switch content := item["content"].(type) {
		case string:
			text = content
		case []any:
			if len(content) > 0 {
				part, _ := content[0].(map[string]any)
				text, _ = part["text"].(string)
			}
		}
		if isCodexOfficialBasePrompt(text) {
			hasBase = true
			if !checkTurn {
				break
			}
		}
	}
	return hasBase, false
}

// GPT-6.2+ clients may supply their own initial developer policy instead of
// the bundled Codex base. Check the original role, before rewriting system.
func codexClientSuppliesPrefix(model string, input any) bool {
	items, _ := input.([]any)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if isCodexPrefixMetadata(item["type"]) {
			continue
		}
		if item["role"] != "developer" || (item["type"] != nil && item["type"] != "message") || !openai.IsGPT62OrLater(model) {
			return false
		}
		// The gateway may already have inserted an image hint into an empty prefix.
		return extractTextFromContent(item["content"]) != codexImageGenerationBridgeText
	}
	return false
}

// codexOutboundBasePrompt returns the official Codex base prompt for outbound
// Codex requests, or an empty string for native CN Responses upstreams.
func codexOutboundBasePrompt(account *Account, model string) string {
	if account.UsesNativeCNResponses() {
		return ""
	}
	return defaultCodexSynthInstructions(model)
}

func newCodexDeveloperInputMessage(text string) map[string]any {
	return map[string]any{
		"type":    "message",
		"role":    "developer",
		"content": []any{map[string]any{"type": "input_text", "text": text}},
	}
}

func newCodexUserInputMessage(text string) map[string]any {
	return map[string]any{"type": "message", "role": "user", "content": text}
}

func codexMutableInputSlice(reqBody map[string]any) ([]any, bool) {
	switch v := reqBody["input"].(type) {
	case nil:
		return nil, true
	case []any:
		return v, true
	case string:
		if strings.TrimSpace(v) != "" {
			return []any{newCodexUserInputMessage(v)}, true
		}
		return nil, true
	default:
		return nil, false
	}
}

// appendCodexDeveloperMessageToInput appends a developer message right after
// leading metadata and developer items, deduplicating by marker.
func appendCodexDeveloperMessageToInput(reqBody map[string]any, text, marker string) bool {
	if len(reqBody) == 0 || strings.TrimSpace(text) == "" {
		return false
	}
	input, ok := codexMutableInputSlice(reqBody)
	if !ok {
		return false
	}
	if marker != "" && codexInstructionsContainText(reqBody, input, marker) {
		return false
	}
	at := 0
	for at < len(input) {
		item, ok := input[at].(map[string]any)
		if !ok {
			break
		}
		if isCodexPrefixMetadata(item["type"]) || item["role"] == "developer" {
			at++
			continue
		}
		break
	}
	reqBody["input"] = slices.Insert(input, at, any(newCodexDeveloperInputMessage(text)))
	return true
}

func codexInstructionsContainText(reqBody map[string]any, input []any, marker string) bool {
	instructions, _ := reqBody["instructions"].(string)
	if strings.Contains(instructions, marker) {
		return true
	}
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		if item["role"] != "developer" && item["role"] != "system" {
			continue
		}
		if itemType, hasType := item["type"]; hasType && itemType != "message" {
			continue
		}
		if strings.Contains(extractTextFromContent(item["content"]), marker) {
			return true
		}
	}
	return false
}

// rewriteCodexSystemMessagesToDeveloper rewrites role:"system" items in input
// to role:"developer" in place without mirroring into top-level instructions.
func rewriteCodexSystemMessagesToDeveloper(reqBody map[string]any) bool {
	input, ok := reqBody["input"].([]any)
	if !ok || len(input) == 0 {
		return false
	}
	modified := false
	for _, item := range input {
		m, ok := item.(map[string]any)
		if !ok || m["role"] != "system" {
			continue
		}
		_, hasType := m["type"]
		for key, value := range codexSystemMessageDeveloperFields(hasType, m["content"]) {
			m[key] = value
		}
		normalizeCodexSystemTextParts(m["content"])
		modified = true
	}
	return modified
}

// codexSystemMessageDeveloperFields returns the updated fields for converting a
// system item to developer: role="developer", default type="message", and
// string content wrapped as an input_text part array.
func codexSystemMessageDeveloperFields(hasType bool, content any) map[string]any {
	fields := map[string]any{"role": "developer"}
	if !hasType {
		fields["type"] = "message"
	}
	if text, ok := content.(string); ok {
		fields["content"] = []any{map[string]any{"type": "input_text", "text": text}}
	}
	return fields
}

func isCodexLegacyTextPart(partType string, hasStringText bool) bool {
	return partType == "text" && hasStringText
}

func normalizeCodexSystemTextParts(content any) {
	parts, _ := content.([]any)
	for _, raw := range parts {
		part, _ := raw.(map[string]any)
		partType, _ := part["type"].(string)
		_, hasStringText := part["text"].(string)
		if isCodexLegacyTextPart(partType, hasStringText) {
			part["type"] = "input_text"
		}
	}
}

// moveCodexInstructionsToInput prepends official basePrompt and non-empty
// top-level instructions as developer messages after leading metadata,
// then removes top-level instructions. Continuation requests keep non-empty
// instructions at top level and only strip blank or non-string values.
func moveCodexInstructionsToInput(reqBody map[string]any, basePrompt string) bool {
	instructions, hasInstructions := reqBody["instructions"]
	input, inputSupported := codexMutableInputSlice(reqBody)
	continuation := hasNonEmptyString(reqBody["previous_response_id"]) || reqBody["conversation"] != nil
	checkTurn := !continuation && hasNonEmptyString(instructions) && openai.IsGPT62OrLater(firstNonEmptyString(reqBody["model"]))
	hasBase, keepTurn := codexInputInstructionContext(input, checkTurn)
	plan := codexInstructionPlan{canPrepend: inputSupported && !continuation, hasBase: hasBase, keepTurn: keepTurn}
	deleteInstructions, prefix := plan.build(instructions, hasInstructions, basePrompt)
	if deleteInstructions {
		delete(reqBody, "instructions")
	}
	if len(prefix) == 0 {
		return deleteInstructions
	}
	at := 0
	for at < len(input) {
		item, _ := input[at].(map[string]any)
		if !isCodexPrefixMetadata(item["type"]) {
			break
		}
		at++
	}
	reqBody["input"] = slices.Insert(input, at, prefix...)
	return true
}

// Both decoded HTTP requests and raw WS/passthrough frames use the same
// insertion rules. Only a fresh request can grow a developer prefix.
type codexInstructionPlan struct {
	canPrepend bool
	hasBase    bool
	keepTurn   bool
}

func (p codexInstructionPlan) build(instructions any, hasInstructions bool, basePrompt string) (bool, []any) {
	text, _ := instructions.(string)
	if strings.TrimSpace(text) == "" {
		text = ""
	}
	if !p.canPrepend {
		return hasInstructions && text == "", nil
	}
	var prefix []any
	if strings.TrimSpace(basePrompt) != "" && !isCodexOfficialBasePrompt(text) && !p.hasBase {
		prefix = append(prefix, newCodexDeveloperInputMessage(basePrompt))
	}
	if p.keepTurn && text != "" {
		return false, prefix
	}
	if text != "" {
		prefix = append(prefix, newCodexDeveloperInputMessage(text))
	}
	return hasInstructions, prefix
}

func useOpenCodeReplayPolicy(model, userAgent string) bool {
	return strings.HasPrefix(strings.ToLower(userAgent), "opencode/") && openai.IsGPT62OrLater(model)
}

// OpenCode sends its project instructions at the top level on every stateless replay.
// Move them into the reusable prefix only when the client supplies the whole
// conversation and there are no other instructions whose precedence could change.
func prefixOpenCodeReplayInstructions(reqBody map[string]any, model, userAgent string) bool {
	if !useOpenCodeReplayPolicy(model, userAgent) {
		return false
	}
	if reqBody["store"] != false || reqBody["previous_response_id"] != nil || reqBody["conversation"] != nil ||
		reqBody["prompt"] != nil || !hasNonEmptyString(reqBody["prompt_cache_key"]) {
		return false
	}
	instructions, _ := reqBody["instructions"].(string)
	input, _ := reqBody["input"].([]any)
	if strings.TrimSpace(instructions) == "" || len(input) == 0 {
		return false
	}
	first, _ := input[0].(map[string]any)
	if first["role"] != "user" {
		return false
	}
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		switch item["type"] {
		case nil, "message":
			if item["role"] != "user" && item["role"] != "assistant" {
				return false
			}
		case "reasoning", "function_call", "function_call_output":
		default:
			return false
		}
	}
	reqBody["input"] = append([]any{map[string]any{"type": "message", "role": "developer", "content": instructions}}, input...)
	reqBody["instructions"] = ""
	return true
}
