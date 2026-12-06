package controller

import (
	"bufio"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shirou/gopsutil/disk"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const studioMediaPrefix = "/api/retail/studio/media/"

var errStudioMedia = errors.New("invalid studio image")
var errStudioDisk = errors.New("insufficient studio storage")

// Limit simultaneous full-image decodes to protect the small production host.
var studioPreviewSlots = make(chan struct{}, 2)

// readStudioIntent bounds multipart metadata separately and spools the single image to the account volume.
func readStudioIntent(c *gin.Context, dir string, in *studioIntent) (*os.File, error) {
	if c.ContentType() != "multipart/form-data" {
		return nil, common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20), in)
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.StudioReferenceLimit+(1<<20))
	parts, err := c.Request.MultipartReader()
	if err != nil {
		return nil, err
	}
	metadata, err := parts.NextPart()
	if err != nil || metadata.FormName() != "intent" || metadata.FileName() != "" {
		return nil, errStudioMedia
	}
	raw, err := io.ReadAll(io.LimitReader(metadata, (512<<10)+1))
	if err != nil || len(raw) > 512<<10 || common.Unmarshal(raw, in) != nil {
		return nil, errStudioMedia
	}
	image, err := parts.NextPart()
	if err != nil || image.FormName() != "image" || image.FileName() == "" {
		return nil, errStudioMedia
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	// Do not spool a large upload on a volume already close to the history reserve.
	space, err := disk.Usage(dir)
	if err != nil || space.Free < 512<<20 {
		return nil, errStudioDisk
	}
	f, err := os.CreateTemp(dir, "reference-*.part")
	if err != nil {
		return nil, err
	}
	// Spooling avoids allocating 50 MiB per connection; charge only after a complete, valid upload.
	size, err := io.Copy(f, io.LimitReader(image, service.StudioReferenceLimit+1))
	if err == nil && size > service.StudioReferenceLimit {
		err = &http.MaxBytesError{Limit: service.StudioReferenceLimit}
	}
	if err == nil {
		_, err = parts.NextPart()
		if err == nil {
			err = errStudioMedia
		} else if errors.Is(err, io.EOF) {
			_, err = studioMediaType(f)
		}
	}
	if err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}

// studioMediaType checks the bytes at the start of a seekable file without moving its cursor.
func studioMediaType(f *os.File) (string, error) {
	var signature [512]byte
	n, err := f.ReadAt(signature[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	mimeType := http.DetectContentType(signature[:n])
	if mimeType != "image/png" && mimeType != "image/jpeg" && mimeType != "image/webp" {
		return "", errStudioMedia
	}
	return mimeType, nil
}

// storeStudioImage commits decoded raster bytes before a history snapshot references them.
func storeStudioImage(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "result-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

var errStudioVideoAccountingPending = errors.New("video accounting is pending")

// deleteStudioRecord 隐藏记录后清理附件；未结算视频必须保留恢复凭据，清理程序稍后重试。
func deleteStudioRecord(key string) error {
	// 未结算任务必须保留恢复凭据，删除历史和定期清理均遵守此约束。
	if studioVideoAccountingPending(key) {
		return errStudioVideoAccountingPending
	}
	if err := os.Remove(key + ".record"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err := errors.Join(removeStudioMedia(key+".reference"), removeStudioMedia(key+".result"), removeStudioMedia(key+".video"), removeStudioMedia(key+".video-state"), removeStudioMedia(key+".video-lock"))
	// Enumerate this UUID's attachment names even after a partially committed run.
	for _, prefix := range []string{"chat", "result", "reference"} {
		matches, globErr := filepath.Glob(key + "." + prefix + "-*")
		err = errors.Join(err, globErr)
		for _, path := range matches {
			err = errors.Join(err, removeStudioMedia(path))
		}
	}
	return err
}

// removeStudioMedia makes repeated cleanup safe after deletion or an interrupted write.
func removeStudioMedia(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ReadStudioMedia serves a fixed role under the logged-in owner's unexpired record.
func ReadStudioMedia(c *gin.Context) {
	id, role := c.Param("id"), c.Param("role")
	index, parseErr := strconv.Atoi(strings.TrimPrefix(role, "chat-"))
	chat := parseErr == nil && index >= 0 && role == studioChatRole(index)
	if !historyID(id) || (!chat && !studioImageRole(role) && role != "video") {
		historyError(c, 404)
		return
	}
	key := filepath.Join(studioOwnerDir(c), id)
	record, err := os.Open(key + ".record")
	if err != nil {
		historyError(c, 404)
		return
	}
	head, err := readStudioHistoryHead(bufio.NewReader(record))
	record.Close()
	if err != nil || studioRecordExpired(head, key, time.Now()) || (chat && head.Mode != "text") || (!chat && role != "video" && head.Mode != "image") || (role == "video" && head.Mode != "video") {
		historyError(c, 404)
		return
	}
	f, err := os.Open(key + "." + role)
	if err != nil {
		historyError(c, 404)
		return
	}
	defer f.Close()
	mimeType, err := studioMediaType(f)
	if role == "video" {
		var signature [512]byte
		n, readErr := f.ReadAt(signature[:], 0)
		mimeType = http.DetectContentType(signature[:n])
		err = readErr
		if errors.Is(err, io.EOF) {
			err = nil
		}
		if mimeType != "video/mp4" {
			err = errStudioMedia
		}
	}
	if err != nil {
		historyError(c, 404)
		return
	}
	// Previews are derived only after the owner and history checks above succeed.
	if c.Query("preview") == "1" && role != "video" && serveStudioPreview(c, f, mimeType) {
		return
	}
	ext := strings.TrimPrefix(strings.TrimPrefix(mimeType, "image/"), "video/")
	c.Header("Content-Type", mimeType)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": role + "." + ext}))
	http.ServeContent(c.Writer, c.Request, role+"."+ext, time.Time{}, f)
}

// serveStudioPreview 缩小受保护的图片，过大或无法解码时交给调用方返回原图。
// 并发数和像素数都有上限，避免历史图片集中加载时耗尽服务器内存。
// @param c 已完成图片所属用户和历史有效性检查的请求。
// @param f 已打开且保持原始内容不变的图片文件。
// @param mimeType 原始图片的类型。
// @return 成功发送缩略图时返回 true，其余情况由调用方读取原图。
func serveStudioPreview(c *gin.Context, f *os.File, mimeType string) bool {
	select {
	case studioPreviewSlots <- struct{}{}:
		defer func() { <-studioPreviewSlots }()
	case <-c.Request.Context().Done():
		return false
	}
	config, _, err := image.DecodeConfig(f)
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 16000000 {
		_, _ = f.Seek(0, io.SeekStart)
		return false
	}
	const limit = 768
	if config.Width <= limit && config.Height <= limit {
		_, _ = f.Seek(0, io.SeekStart)
		return false
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return false
	}
	original, _, err := image.Decode(f)
	if err != nil {
		_, _ = f.Seek(0, io.SeekStart)
		return false
	}
	width, height := config.Width, config.Height
	if width >= height {
		height = max(1, height*limit/width)
		width = limit
	} else {
		width = max(1, width*limit/height)
		height = limit
	}
	preview := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(preview, preview.Bounds(), original, original.Bounds(), draw.Over, nil)
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if mimeType == "image/jpeg" {
		c.Header("Content-Type", "image/jpeg")
		_ = jpeg.Encode(c.Writer, preview, &jpeg.Options{Quality: 82})
	} else {
		// PNG preserves transparent pixels in uploaded PNG and WebP references.
		c.Header("Content-Type", "image/png")
		_ = png.Encode(c.Writer, preview)
	}
	return true
}
