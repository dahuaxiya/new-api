package service

import (
	"encoding/base64"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestStudioReferenceJSONCompatibility verifies the configured JSON-only channel receives the same original bytes.
func TestStudioReferenceJSONCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reference")
	image := []byte("\x89PNG\r\n\x1a\noriginal image")
	require.NoError(t, os.WriteFile(path, image, 0600))
	raw := []byte(`{"model":"gpt-image-2","prompt":"the \"tree\"","quality":"high","n":1,"stream":false}`)
	req := httptest.NewRequest("POST", "/v1/images/edits", strings.NewReader(string(raw)))
	require.NoError(t, attachStudioReference(req, raw, path, true))
	defer req.Body.Close()
	payload, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.EqualValues(t, len(payload), req.ContentLength)
	require.Equal(t, "application/json", req.Header.Get("Content-Type"))
	var decoded struct {
		Prompt string
		Images []struct {
			URL string `json:"image_url"`
		}
	}
	require.NoError(t, common.Unmarshal(payload, &decoded))
	require.Equal(t, "the \"tree\"", decoded.Prompt)
	require.Len(t, decoded.Images, 1)
	require.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(image), decoded.Images[0].URL)
}

// TestRetailToolOutputPictures 验证旧会话中的工具截图通过两端校验，外链及替换后的图片仍被拒绝。
func TestRetailToolOutputPictures(t *testing.T) {
	const png = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	for _, kind := range []string{"function_call_output", "custom_tool_call_output"} {
		raw := []byte(`{"input":[{"type":"` + kind + `","output":[{"type":"input_image","image_url":"` + png + `"}]}]}`)
		require.Error(t, validateRetailChat(raw, nil, true, ""))
		imgs, err := retailResponsesPictures(raw)
		require.NoError(t, err)
		require.Equal(t, map[int]string{0: png}, imgs)
		require.NoError(t, validateRetailChat(raw, map[string]int{png: 1}, true, ""))
		external := []byte(strings.ReplaceAll(string(raw), png, "https://example.com/image.png"))
		_, err = retailResponsesPictures(external)
		require.Error(t, err)
		require.Error(t, validateRetailChat(external, map[string]int{png: 1}, true, ""))
	}
}

// TestRetailChatPictureBoundary verifies the original media is counted, and unsupported sources never reach dispatch.
func TestRetailChatPictureBoundary(t *testing.T) {
	const png = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	const image = `{"type":"image_url","image_url":{"url":"` + png + `"}}`
	const raw = `{"messages":[{"role":"user","content":[` + image + `,` + image + `]}]}`
	checks := 0
	images, err := retailChatPictures([]byte(raw), func() (bool, error) {
		checks++
		return true, nil
	})
	require.NoError(t, err)
	require.Equal(t, map[int]string{0: png, 1: png}, images)
	require.Equal(t, 1, checks, "one capability read for a multi-image request")
	// Removing or replacing just one occurrence invalidates the outbound request.
	for _, changed := range []string{strings.Replace(raw, image+",", "", 1), strings.Replace(raw, png, "https://example.com/image.png", 1)} {
		require.Error(t, validateRetailChat([]byte(changed), map[string]int{png: 2}, false, ""))
	}
	for _, source := range []string{"https://example.com/image.png", "data:image/png;base64,broken", "file:///image.png"} {
		_, err := retailChatPictures([]byte(strings.Replace(raw, png, source, 1)), allowTestChatImages)
		var field retailFieldError
		require.ErrorAs(t, err, &field)
		require.Equal(t, "messages.0.content.0.image_url.url", field.field)
	}
}

// TestRetailChatModelVision 验证常用视觉模型无需渠道登记，精确匹配不会误放开文本模型或未知后缀。
func TestRetailChatModelVision(t *testing.T) {
	for _, name := range []string{
		"gemini-4-neon", "gemini-4-neon-xhigh", "gemini-4-carbon-high",
		"gpt-6.3-astra", "claude-opus-5", "deepseek-v4.1-flash",
		"glm-5.3-flash", "grok-4.7", "kimi-k2.7-code",
	} {
		require.True(t, RetailChatAcceptsImages(name, model.ChatImageAuto, nil), name)
	}
	for _, name := range []string{
		"", "deepseek-v4-pro", "glm-5.3", "glm-5.3-prime",
		"gemini-4-neon-unknown", "private-model",
	} {
		require.False(t, RetailChatAcceptsImages(name, model.ChatImageAuto, nil), name)
	}
	// 原渠道登记是目录外的补充，不能让其他模型或空映射继承其能力。
	require.True(t, RetailChatAcceptsImages("private-model", model.ChatImageAuto, []string{"private-model"}))
	require.False(t, RetailChatAcceptsImages("private-model-2", model.ChatImageAuto, []string{"private-model"}))
	require.False(t, RetailChatAcceptsImages("", model.ChatImageEnabled, []string{""}))
	require.True(t, RetailChatAcceptsImages("gemini-4-neon", model.ChatImageAuto, []string{"private-model"}))
}

// allowTestChatImages lets validation-only tests admit an image without setting up a route or database.
func allowTestChatImages() (bool, error) { return true, nil }

// TestRetailClaudePictures 验证 Magpie 转成的 Claude 历史截图能登记并参与同一媒体校验。
func TestRetailClaudePictures(t *testing.T) {
	const png = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	const payload = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	raw := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"inspect the screenshots"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + payload + `"}}]},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"path":"screen.png"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"screenshot"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + payload + `"}}]}]}],"tools":[{"name":"Read","input_schema":{"type":"object"}}]}`)

	require.Error(t, validateRetailChat(raw, nil, false, ""))
	pictures, err := retailRequestPictures(raw, "/v1/messages", nil)
	require.NoError(t, err)
	require.Equal(t, map[int]string{0: png, 1: png}, pictures)
	require.NoError(t, validateRetailChat(raw, map[string]int{png: 2}, false, ""))

	external := []byte(strings.Replace(string(raw),
		`"source":{"type":"base64","media_type":"image/png","data":"`+payload+`"}`,
		`"source":{"type":"url","url":"https://example.com/screen.png"}`, 1))
	_, err = retailClaudePictures(external)
	require.Error(t, err)
}

// TestResponsesReplayBudget 验证包含原图和历史预览的请求以完整 JSON 为界，规范化后仍传递原图。
func TestResponsesReplayBudget(t *testing.T) {
	previous := constant.MaxRequestBodyMB
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })
	constant.MaxRequestBodyMB = 32
	original, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=")
	require.NoError(t, err)
	// 同一张大图分别作为用户图片、工具预览和历史生成图出现，覆盖单张 4、累计 16、整包 24 MiB 三个旧门槛。
	data := make([]byte, 6<<20+1)
	copy(data, original)
	encoded := base64.StdEncoding.EncodeToString(data)
	uri := "data:image/png;base64," + encoded
	part := `{"type":"input_image","image_url":"` + uri + `"}`
	input := `[{"role":"user","content":[` + part + `]},{"type":"function_call_output","output":[` + part + `]},{"type":"image_generation_call","status":"completed","result":"` + encoded + `"}]`
	body := `{"model":"vision","input":` + input + `}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	require.NoError(t, PrepareRetailResponsesInput(c, []byte(input), nil))
	store, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	raw, err := store.Bytes()
	require.NoError(t, err)
	require.Greater(t, len(raw), 24<<20)
	pictures, err := retailResponsesPictures(raw)
	require.NoError(t, err)
	require.Equal(t, map[int]string{0: uri, 1: uri, 2: uri}, pictures)
	require.NoError(t, validateRetailChat(raw, map[string]int{uri: 3}, true, ""))

	// 相同图片在原生 Chat 入口仍有单张限制。
	_, err = retailChatPictures([]byte(`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"`+uri+`"}}]}]}`), allowTestChatImages)
	var size *retailPictureSizeError
	require.ErrorAs(t, err, &size)
	require.Equal(t, "image_single_byte_limit", size.rule)
	require.Equal(t, int64(8<<20), retailBodyLimit("/v1/chat/completions"))
}

// TestResponsesCompleteBodyBoundary 校验元数据也占预算，完整 JSON 恰好等于上限可读，多一个字节就拒绝。
func TestResponsesCompleteBodyBoundary(t *testing.T) {
	previous := constant.MaxRequestBodyMB
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })
	constant.MaxRequestBodyMB = 1
	const prefix = `{"model":"m","input":"ok","metadata":{"note":"`
	const suffix = `"}}`
	for _, extra := range []int{0, 1} {
		body := prefix + strings.Repeat("a", (1<<20)-len(prefix)-len(suffix)+extra) + suffix
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
		_, err := common.GetBodyStorage(c)
		if extra == 1 {
			require.ErrorIs(t, err, common.ErrRequestBodyTooLarge)
		} else {
			require.NoError(t, err)
			require.NoError(t, PrepareRetailResponsesInput(c, []byte(gjson.Get(body, "input").Raw), nil))
		}
		common.CleanupBodyStorage(c)
	}
	require.Equal(t, int64(1<<20), retailBodyLimit("/v1/responses"))
	require.Equal(t, int64(1<<20), retailBodyLimit("/v1/messages"))
}

// TestClaudeMessagesReplayBudget 覆盖用户图片及工具结果同时回传；既越过旧单图、累计和整包门槛，也核对出站图片白名单。
func TestClaudeMessagesReplayBudget(t *testing.T) {
	previous := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 12
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })
	original, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=")
	require.NoError(t, err)
	// 填充在已知合法的 PNG 头之后，分别构造 4 MiB + 1 字节、2 MiB 的历史图片。
	block := func(n int) (string, string) {
		data := make([]byte, n)
		copy(data, original)
		encoded := base64.StdEncoding.EncodeToString(data)
		return `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + encoded + `"}}`, "data:image/png;base64," + encoded
	}
	first, a := block(4<<20 + 1)
	second, b := block(2 << 20)
	raw := []byte(`{"model":"vision","messages":[{"role":"user","content":[` + first + `]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[` + second + `]}]}]}`)
	require.Greater(t, len(raw), 8<<20)
	require.Less(t, int64(len(raw)), retailBodyLimit("/v1/messages"))
	pics, err := retailRequestPictures(raw, "/v1/messages", nil)
	require.NoError(t, err)
	require.Len(t, pics, 2)
	require.NoError(t, validateRetailChat(raw, map[string]int{a: 1, b: 1}, false, ""))
	require.Error(t, validateRetailChat(raw, map[string]int{a: 1}, false, ""))
}

// TestRetailChatImageProtocol verifies that advanced paths match the incoming alias before expanding the target model.
func TestRetailChatImageProtocol(t *testing.T) {
	ch := model.Channel{Type: constant.ChannelTypeAdvancedCustom, BaseURL: common.GetPointer("https://example.org"), OtherSettings: `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/chat/completions","models":["alias"],"upstream_path":"/v1/{model}/messages"},{"incoming_path":"/v1/chat/completions","upstream_path":"/v1beta/{model}:generateContent"}]}}`}
	require.True(t, RetailChatImageProtocol(ch, "alias", "actual"))
	require.False(t, RetailChatImageProtocol(ch, "other", "alias"))
	ch.OtherSettings = "{"
	require.False(t, RetailChatImageProtocol(ch, "alias", "actual"))
	ch.Type = constant.ChannelTypeVLLM
	require.True(t, RetailChatImageProtocol(ch, "alias", "actual"))
}
