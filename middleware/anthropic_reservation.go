package middleware

import (
	"encoding/json"
	"fmt"

	"github.com/songquanpeng/one-api/relay/anthropic"
)

// The existing ZeoNexus reservation uses serialized bytes as a conservative
// text-token bound. Remote content and server-executed tools cannot use that
// bound: a short URL may expand into an arbitrarily large document. Inline
// base64 images are counted separately so their payload does not inflate the
// reservation past the per-request limit.
func validateAnthropicReservation(request map[string]json.RawMessage) (zeoBinaryInputs, error) {
	var inputs zeoBinaryInputs
	for _, key := range []string{"mcp_servers", "container", "compaction"} {
		if value, exists := request[key]; exists && string(value) != "null" {
			return inputs, fmt.Errorf("此网关暂不支持无法预估预算的 Anthropic %s", key)
		}
	}
	// Context clearing only removes supplied text and does not require another
	// generation. Reserve against the original full body, then let native
	// Anthropic apply the edit or the OpenAI bridge handle a supported edit.
	if context, exists := request["context_management"]; exists {
		if err := anthropic.ValidateContextManagement(context); err != nil {
			return inputs, err
		}
	}
	var tools []struct {
		Type string `json:"type"`
	}
	if value, exists := request["tools"]; exists {
		if err := json.Unmarshal(value, &tools); err != nil {
			return inputs, fmt.Errorf("tools 必须为数组")
		}
		for _, tool := range tools {
			if tool.Type != "" && tool.Type != "custom" {
				return inputs, fmt.Errorf("此网关暂不支持无法预估预算的服务端工具：%s", tool.Type)
			}
		}
	}
	var messages []struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(request["messages"], &messages); err != nil || len(messages) == 0 {
		return inputs, fmt.Errorf("messages 必须为非空数组")
	}
	for _, message := range messages {
		found, err := validateAnthropicTextContent(message.Content)
		if err != nil {
			return inputs, err
		}
		inputs.Images += found.Images
		inputs.Bytes += found.Bytes
	}
	if system, exists := request["system"]; exists {
		found, err := validateAnthropicTextContent(system)
		if err != nil {
			return inputs, err
		}
		inputs.Images += found.Images
		inputs.Bytes += found.Bytes
	}
	return inputs, nil
}

func validateAnthropicTextContent(content json.RawMessage) (zeoBinaryInputs, error) {
	var inputs zeoBinaryInputs
	var text string
	if json.Unmarshal(content, &text) == nil && string(content) != "null" {
		return inputs, nil
	}
	var blocks []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
		Source  json.RawMessage `json:"source"`
	}
	if json.Unmarshal(content, &blocks) != nil || string(content) == "null" {
		return inputs, fmt.Errorf("消息 content 必须为字符串或内容块数组")
	}
	for _, block := range blocks {
		switch block.Type {
		case "text", "tool_use", "thinking", "redacted_thinking":
		case "image":
			payloadBytes, err := validateAnthropicImageBlock(block.Source)
			if err != nil {
				return inputs, err
			}
			inputs.addImage(payloadBytes)
		case "tool_result":
			if len(block.Content) > 0 {
				found, err := validateAnthropicTextContent(block.Content)
				if err != nil {
					return inputs, err
				}
				inputs.Images += found.Images
				inputs.Bytes += found.Bytes
			}
		default:
			return inputs, fmt.Errorf("此网关暂不支持无法预估预算的内容块：%s", block.Type)
		}
	}
	return inputs, nil
}
