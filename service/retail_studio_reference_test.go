package service

import (
	"encoding/base64"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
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
	images, err := retailChatPictures([]byte(raw), true)
	require.NoError(t, err)
	require.Equal(t, map[int]string{0: png, 1: png}, images)
	// Removing or replacing just one occurrence invalidates the outbound request.
	for _, changed := range []string{strings.Replace(raw, image+",", "", 1), strings.Replace(raw, png, "https://example.com/image.png", 1)} {
		require.Error(t, validateRetailChat([]byte(changed), map[string]int{png: 2}, false, ""))
	}
	for _, source := range []string{"https://example.com/image.png", "data:image/png;base64,broken", "file:///image.png"} {
		_, err := retailChatPictures([]byte(strings.Replace(raw, png, source, 1)), true)
		var field retailFieldError
		require.ErrorAs(t, err, &field)
		require.Equal(t, "messages.0.content.0.image_url.url", field.field)
	}
}

// TestRetailClaudePictures 验证 Magpie 转成的 Claude 历史截图能登记并参与同一媒体校验。
func TestRetailClaudePictures(t *testing.T) {
	const png = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	const payload = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	raw := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"inspect the screenshots"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + payload + `"}}]},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"path":"screen.png"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"screenshot"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + payload + `"}}]}]}],"tools":[{"name":"Read","input_schema":{"type":"object"}}]}`)

	require.Error(t, validateRetailChat(raw, nil, false, ""))
	pictures, err := retailRequestPictures(raw, "/v1/messages", false)
	require.NoError(t, err)
	require.Equal(t, map[int]string{0: png, 1: png}, pictures)
	require.NoError(t, validateRetailChat(raw, map[string]int{png: 2}, false, ""))

	external := []byte(strings.Replace(string(raw),
		`"source":{"type":"base64","media_type":"image/png","data":"`+payload+`"}`,
		`"source":{"type":"url","url":"https://example.com/screen.png"}`, 1))
	_, err = retailClaudePictures(external)
	require.Error(t, err)
}

// TestResponsesReplayBudget checks padding-sensitive byte boundaries and the message returned to SDK clients.
func TestResponsesReplayBudget(t *testing.T) {
	t.Setenv("RETAIL_RESPONSES_IMAGE_TOTAL_MIB", "5")
	original, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=")
	require.NoError(t, err)
	// Padding after the image models different payload lengths without changing the 1x1 header.
	imageURI := func(size int) string {
		data := make([]byte, size)
		copy(data, original)
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	}
	const mib = 1 << 20
	first := imageURI(4 * mib)
	for _, tc := range []struct {
		next        int
		rule        string
		used, limit int
	}{
		{mib, "", 0, 0}, {mib + 1, "image_total_byte_limit", 5*mib + 1, 5 * mib}, {4*mib + 1, "image_single_byte_limit", 4*mib + 1, 4 * mib},
	} {
		raw := []byte(`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"` + first + `"}]},{"type":"function_call_output","output":[{"type":"input_image","image_url":"` + imageURI(tc.next) + `"}]}]}`)
		pictures, err := retailResponsesPictures(raw)
		if tc.rule == "" {
			require.NoError(t, err)
			require.Len(t, pictures, 2)
			continue
		}
		var size *retailPictureSizeError
		require.ErrorAs(t, err, &size)
		require.Equal(t, tc.rule, size.rule)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		c.Request.Header.Set("Accept-Language", "en")
		api := retailRejection(c, "input", "register_media", err)
		require.Equal(t, 400, api.StatusCode)
		require.Equal(t, "image_url", api.ToOpenAIError().Param)
		require.Contains(t, api.ToOpenAIError().Message, strconv.Itoa(tc.used))
		require.Contains(t, api.ToOpenAIError().Message, strconv.Itoa(tc.limit/mib)+" MiB")
	}
	require.Equal(t, 8*mib, retailBodyLimit("/v1/messages"))
	t.Setenv("RETAIL_RESPONSES_IMAGE_TOTAL_MIB", "16")
	require.Equal(t, 24*mib, retailBodyLimit("/v1/responses"))
}
