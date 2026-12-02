package middleware

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/songquanpeng/one-api/common/config"
)

// Binary inputs cannot be bounded by the serialized body size the ZeoNexus
// reservation uses as a conservative text-token bound: a short remote URL may
// expand into an arbitrarily large fetch. Inline base64 payloads are different —
// they travel inside the body, so the transport limit already caps them, and a
// fixed per-image allowance replaces their (inflated) base64 byte count.
const zeoBinaryInputUnsupported = "此网关暂不支持无法预估预算的图像或音频输入"

var zeoBase64ImageMediaTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/gif":  true,
	"image/webp": true,
}

// zeoBinaryInputs counts inline binary content accepted for reservation.
type zeoBinaryInputs struct {
	Images int   // number of inline images
	Bytes  int64 // inline payload bytes already included in the body size
}

func (inputs *zeoBinaryInputs) addImage(payloadBytes int64) {
	inputs.Images++
	inputs.Bytes += payloadBytes
}

// applyImageReservation swaps the base64 payload out of the byte bound and
// charges a conservative per-image token allowance instead.
func applyImageReservation(bodyBound int64, inputs zeoBinaryInputs) int64 {
	if inputs.Images == 0 {
		return bodyBound
	}
	bound := bodyBound - inputs.Bytes + int64(inputs.Images)*config.ZeoNexusImageReserveTokens
	if bound < 1024 {
		bound = 1024
	}
	return bound
}

// validateAnthropicImageBlock accepts only inline base64 image blocks and
// returns the payload length carried by the request body.
func validateAnthropicImageBlock(source json.RawMessage) (int64, error) {
	if !config.ZeoNexusAllowBase64Images {
		return 0, fmt.Errorf("此网关暂不支持无法预估预算的内容块：image")
	}
	var src struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	}
	if err := json.Unmarshal(source, &src); err != nil {
		return 0, fmt.Errorf("图像内容块格式错误")
	}
	if src.Type != "base64" {
		return 0, fmt.Errorf("此网关仅支持 base64 图像内容块：%s", src.Type)
	}
	if !zeoBase64ImageMediaTypes[src.MediaType] {
		return 0, fmt.Errorf("不支持的图像类型：%s", src.MediaType)
	}
	if src.Data == "" {
		return 0, fmt.Errorf("图像内容不能为空")
	}
	return int64(len(src.Data)), nil
}

// validateOpenAIBinaryInputs mirrors the Anthropic rule for the OpenAI bridge,
// which receives images as image_url data URIs after translation.
func validateOpenAIBinaryInputs(body []byte) (zeoBinaryInputs, error) {
	var inputs zeoBinaryInputs
	if !config.ZeoNexusAllowBase64Images {
		return inputs, fmt.Errorf(zeoBinaryInputUnsupported)
	}
	var request struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		return inputs, fmt.Errorf(zeoBinaryInputUnsupported)
	}
	for _, message := range request.Messages {
		if len(message.Content) == 0 {
			continue
		}
		var parts []struct {
			Type     string `json:"type"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if json.Unmarshal(message.Content, &parts) != nil {
			// String content carries no binary input.
			continue
		}
		for _, part := range parts {
			switch part.Type {
			case "image_url":
				if !strings.HasPrefix(part.ImageURL.URL, "data:image/") {
					return inputs, fmt.Errorf("此网关仅支持 base64 图像输入")
				}
				inputs.addImage(int64(len(part.ImageURL.URL)))
			case "input_audio":
				return inputs, fmt.Errorf(zeoBinaryInputUnsupported)
			}
		}
	}
	return inputs, nil
}
