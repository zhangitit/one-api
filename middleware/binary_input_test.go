package middleware

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
)

// 1x1 transparent PNG, then a larger JPEG-like payload for the size tests.
const zeoTestPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func withBase64Images(t *testing.T, enabled bool) {
	t.Helper()
	previous := config.ZeoNexusAllowBase64Images
	config.ZeoNexusAllowBase64Images = enabled
	t.Cleanup(func() { config.ZeoNexusAllowBase64Images = previous })
}

func reserveRequest(t *testing.T, path, body string) (int64, int64, error) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", path, strings.NewReader(body))
	return prepareZeoReservation(c)
}

func TestAnthropicBase64ImageReservation(t *testing.T) {
	withBase64Images(t, true)
	body := `{"model":"alias","max_tokens":128,"messages":[{"role":"user","content":[` +
		`{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"` + zeoTestPNG + `"}},` +
		`{"type":"text","text":"这张截图里是什么"}]}]}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
	prompt, output, err := prepareZeoReservation(c)
	expected := int64(len(body)) + 1024 - int64(len(zeoTestPNG)) + config.ZeoNexusImageReserveTokens
	if err != nil || prompt != expected || output != 128 {
		t.Fatalf("image reservation = %d (want %d), output %d, err %v", prompt, expected, output, err)
	}
	after, _ := common.GetRequestBody(c)
	if string(after) != body {
		t.Fatal("image reservation rewrote the native request")
	}
}

func TestAnthropicBase64ImageStaysUnderRequestLimit(t *testing.T) {
	withBase64Images(t, true)
	huge := strings.Repeat("A", 300*1024) // ~300 KB payload, still under the body limit
	body := `{"model":"alias","max_tokens":128,"messages":[{"role":"user","content":[` +
		`{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"` + huge + `"}}]}]}`
	prompt, output, err := reserveRequest(t, "/v1/messages", body)
	if err != nil {
		t.Fatalf("large image rejected by the reservation: %v", err)
	}
	if prompt+output > config.ZeoNexusMaxReserveTokens {
		t.Fatalf("image reservation %d exceeds the per-request limit %d", prompt+output, config.ZeoNexusMaxReserveTokens)
	}
	if prompt > config.ZeoNexusImageReserveTokens+4096 {
		t.Fatalf("image payload leaked into the byte bound: %d", prompt)
	}
}

func TestAnthropicImageRejectedWhenDisabled(t *testing.T) {
	withBase64Images(t, false)
	body := `{"model":"alias","max_tokens":1,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + zeoTestPNG + `"}}]}]}`
	if _, _, err := reserveRequest(t, "/v1/messages", body); err == nil {
		t.Fatal("base64 image accepted while the gateway disables inline images")
	}
}

func TestAnthropicImageRejectsUnboundedOrInvalidSources(t *testing.T) {
	withBase64Images(t, true)
	for _, block := range []string{
		`{"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}`,
		`{"type":"image","source":{"type":"base64","media_type":"image/svg+xml","data":"PHN2Zz4="}}`,
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":""}}`,
		`{"type":"image","source":{"type":"file","file_id":"f"}}`,
		`{"type":"image"}`,
	} {
		body := `{"model":"alias","max_tokens":1,"messages":[{"role":"user","content":[` + block + `]}]}`
		if _, _, err := reserveRequest(t, "/v1/messages", body); err == nil {
			t.Fatalf("accepted unsupported image block %s", block)
		}
	}
}

func TestAnthropicImageInsideToolResultIsCounted(t *testing.T) {
	withBase64Images(t, true)
	body := `{"model":"alias","max_tokens":64,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + zeoTestPNG + `"}}]}]}]}`
	prompt, _, err := reserveRequest(t, "/v1/messages", body)
	expected := int64(len(body)) + 1024 - int64(len(zeoTestPNG)) + config.ZeoNexusImageReserveTokens
	if err != nil || prompt != expected {
		t.Fatalf("nested image reservation = %d (want %d), err %v", prompt, expected, err)
	}
}

func TestOpenAIImageDataURIAccepted(t *testing.T) {
	withBase64Images(t, true)
	uri := "data:image/png;base64," + zeoTestPNG
	body := `{"model":"alias","messages":[{"role":"user","content":[{"type":"text","text":"看看这张图"},` +
		`{"type":"image_url","image_url":{"url":"` + uri + `"}}]}]}`
	prompt, output, err := reserveRequest(t, "/v1/chat/completions", body)
	// The chat path injects max_tokens before the body is measured.
	expected := int64(len(body)) + 1024 - int64(len(uri)) + config.ZeoNexusImageReserveTokens
	if err != nil || output != config.ZeoNexusDefaultReserveTokens || prompt < expected {
		t.Fatalf("data URI reservation = %d (want >= %d), output %d, err %v", prompt, expected, output, err)
	}
}

func TestOpenAIImageRejectsRemoteURLAndAudio(t *testing.T) {
	withBase64Images(t, true)
	for _, body := range []string{
		`{"model":"alias","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`,
		`{"model":"alias","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"AAAA","format":"wav"}}]}]}`,
	} {
		if _, _, err := reserveRequest(t, "/v1/chat/completions", body); err == nil {
			t.Fatalf("accepted unbounded binary input %s", body)
		}
	}
}
