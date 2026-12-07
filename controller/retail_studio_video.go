package controller

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/service"
	mp4 "github.com/abema/go-mp4"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const videoUnavailable = "The video is complete, but its file is unavailable. Open this record later to retry retrieval."
const videoUncertain = "Video submission could not be confirmed. Check usage before trying again."
const videoPending = "The video is still processing. Open this record later to continue checking."
const videoReview = "The video could not be delivered. Funds remain reserved while the charge is checked."
const videoRefunded = "The video failed. The reserved funds were released."

var studioVideoTaskID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var studioVideoSeconds = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,12})?$`)
var studioVideoClient = &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

// openStudioVideoSource 只从当前账号的未过期完成记录读取原视频。调用方持有账号锁，
// 成功时负责关闭返回的文件，避免历史删除与打开文件之间发生竞争。
func openStudioVideoSource(dir, id, operation string) (*os.File, *retailprice.VideoRequest, error) {
	key := filepath.Join(dir, id)
	record, err := os.Open(key + ".record")
	if err != nil {
		return nil, nil, errStudioMedia
	}
	reader := bufio.NewReader(record)
	head, err := readStudioHistoryHead(reader)
	var row studioHistoryRecord
	if err == nil {
		err = common.DecodeJson(reader, &row)
	}
	record.Close()
	if err != nil || head.ID != id || head.Mode != "video" || head.expired(time.Now()) ||
		row.ID != id || row.Running || len(row.Entries) != 1 || !row.Entries[0].Complete ||
		row.Entries[0].Video != studioMediaPrefix+id+"/video" {
		return nil, nil, errStudioMedia
	}
	file, err := os.Open(key + ".video")
	if err != nil {
		return nil, nil, errStudioMedia
	}
	// 视频由制品下载流程校验并保存，仍需限定文件大小和实际时长，不能信任浏览器的元数据。
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 76<<20 {
		file.Close()
		return nil, nil, errStudioMedia
	}
	probe, err := mp4.Probe(file)
	if err != nil || probe.Timescale == 0 || probe.Duration == 0 ||
		(operation != "extend" && probe.Duration > uint64(probe.Timescale)*87/10) ||
		(operation == "extend" && (probe.Duration < uint64(probe.Timescale)*2 || probe.Duration > uint64(probe.Timescale)*15)) {
		file.Close()
		return nil, nil, errStudioMedia
	}
	var width, height uint16
	for _, track := range probe.Tracks {
		if track.AVC != nil && !track.Encrypted {
			width, height = track.AVC.Width, track.AVC.Height
			break
		}
	}
	if width == 0 || height == 0 {
		file.Close()
		return nil, nil, errStudioMedia
	}
	// 星行编辑任务的预扣和已核实样本均使用 720p 档位，即使源视频低于 480p。
	resolution := "720p"
	// 预留向上取整到完整秒，结算使用上游实际确认的时长。
	duration := int((probe.Duration + uint64(probe.Timescale) - 1) / uint64(probe.Timescale))
	spec := &retailprice.VideoRequest{Duration: duration, Resolution: resolution, AspectRatio: "16:9"}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, spec, nil
}

// studioVideoImages 仅接受浏览器上传的栅格图片。附件参与请求指纹，但不写入账单、历史或恢复凭据。
type studioVideoImages struct {
	FirstFrame string                `json:"firstFrame,omitempty"`
	References []string              `json:"references,omitempty"`
	LastFrame  string                `json:"lastFrame,omitempty"`
	Keyframes  []studioVideoKeyframe `json:"keyframes,omitempty"`
	Voices     []string              `json:"voices,omitempty"`
	Silent     bool                  `json:"silent,omitempty"`
}

type studioVideoKeyframe struct {
	Image     string  `json:"image"`
	Timestamp float64 `json:"timestamp"`
}

// validate 在预留钱包前校验图片内容、总大小及供应商实际支持的组合。
func (imgs *studioVideoImages) validate(model string, spec *retailprice.VideoRequest) error {
	if imgs == nil {
		return nil
	}
	count := len(imgs.References)
	if count > 7 || len(imgs.Keyframes) > 4 || len(imgs.Voices) > 3 {
		return errStudioMedia
	}
	// Reference-to-video, including pinned frames or voices, is limited to 720p.
	if spec.Resolution == "1080p" && (count > 0 || imgs.LastFrame != "" || len(imgs.Keyframes) > 0 || len(imgs.Voices) > 0) {
		return errStudioMedia
	}
	if count > 0 && model == "grok-imagine-video" && (imgs.FirstFrame != "" || spec.Duration > 10) {
		return errStudioMedia
	}
	if model != "grok-imagine-video-1.5" && (imgs.LastFrame != "" || len(imgs.Keyframes) > 0 || len(imgs.Voices) > 0 || imgs.Silent) {
		return errStudioMedia
	}
	if imgs.Silent && len(imgs.Voices) > 0 {
		return errStudioMedia
	}
	for _, voice := range imgs.Voices {
		switch strings.ToLower(voice) {
		case "eve", "ara", "rex", "sal", "leo":
		default:
			return errStudioMedia
		}
	}
	sources := append([]string(nil), imgs.References...)
	if imgs.LastFrame != "" {
		sources = append(sources, imgs.LastFrame)
	}
	slots := map[int]bool{}
	for _, frame := range imgs.Keyframes {
		slot := int(frame.Timestamp*3 + 0.5)
		if frame.Timestamp <= 0 || frame.Timestamp >= float64(spec.Duration) || slot <= 0 || float64(slot)/3 >= float64(spec.Duration) || slots[slot] {
			return errStudioMedia
		}
		slots[slot] = true
		sources = append(sources, frame.Image)
	}
	if imgs.FirstFrame != "" {
		sources = append(sources, imgs.FirstFrame)
	}
	remaining := 5 << 20
	for _, src := range sources {
		prefix, encoded, ok := strings.Cut(src, ",")
		if !ok || (prefix != "data:image/png;base64" && prefix != "data:image/jpeg;base64" && prefix != "data:image/webp;base64") || len(encoded) > base64.StdEncoding.EncodedLen(remaining) {
			return errStudioMedia
		}
		raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(raw) == 0 || len(raw) > remaining || "data:"+http.DetectContentType(raw)+";base64" != prefix {
			return errStudioMedia
		}
		// 仅解码文件头确认像素尺寸；不要在并发付费请求的校验阶段展开原图。
		cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 64_000_000 {
			return errStudioMedia
		}
		remaining -= len(raw)
	}
	return nil
}

// payload 把首帧和有序参考图映射到不同的 xAI 字段。仅首帧时，供应商按图片比例生成。
func (imgs *studioVideoImages) payload(model, prompt string, video *retailprice.VideoRequest) gin.H {
	body := gin.H{"model": model, "prompt": prompt, "duration": video.Duration, "resolution": video.Resolution, "aspect_ratio": video.AspectRatio}
	if imgs == nil {
		return body
	}
	if imgs.FirstFrame != "" {
		body["image"] = gin.H{"url": imgs.FirstFrame}
		if len(imgs.References) == 0 && imgs.LastFrame == "" && len(imgs.Keyframes) == 0 && len(imgs.Voices) == 0 {
			delete(body, "aspect_ratio")
		}
	}
	if imgs.LastFrame != "" {
		body["last_frame"] = gin.H{"url": imgs.LastFrame}
	}
	if len(imgs.Keyframes) > 0 {
		frames := make([]gin.H, 0, len(imgs.Keyframes))
		for _, frame := range imgs.Keyframes {
			frames = append(frames, gin.H{"image": gin.H{"url": frame.Image}, "timestamp_s": frame.Timestamp})
		}
		body["keyframes"] = frames
	}
	if len(imgs.Voices) > 0 {
		voices := make([]gin.H, 0, len(imgs.Voices))
		for _, voice := range imgs.Voices {
			voices = append(voices, gin.H{"voice_id": voice})
		}
		body["reference_audios"] = voices
	}
	if imgs.Silent {
		body["generate_audio"] = false
	}
	if len(imgs.References) > 0 {
		refs := make([]gin.H, 0, len(imgs.References))
		for _, ref := range imgs.References {
			refs = append(refs, gin.H{"url": ref})
		}
		body["reference_images"] = refs
	}
	return body
}

// studioVideoState 不进入历史 API。任务号、冻结报价和费用凭据必须先落盘，恢复时只能查询已受理任务。
type studioVideoState struct {
	Phase         string            `json:"phase"`
	TaskID        string            `json:"task_id,omitempty"`
	ChannelID     int               `json:"channel_id"`
	TokenID       int               `json:"token_id"`
	Group         string            `json:"group"`
	Quote         retailprice.Quote `json:"quote"`
	RetryAfter    int64             `json:"retry_after"`
	Logged        bool              `json:"logged,omitempty"`
	Duration      int               `json:"duration,omitempty"`
	DurationExact string            `json:"duration_exact,omitempty"`
	Editing       bool              `json:"editing,omitempty"`
	Extending     bool              `json:"extending,omitempty"`
}

// studioVideoAccountingPending 保护未完成核账的持久化凭据，读取失败时也保留记录供排查。
func studioVideoAccountingPending(key string) bool {
	raw, err := os.ReadFile(key + ".video-state")
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	var state studioVideoState
	if err != nil || common.Unmarshal(raw, &state) != nil {
		return true
	}
	return state.Phase != "finished" && state.Phase != "failed" && !(state.Phase == "settled" && state.Logged)
}

// storeStudioVideoState 原子替换私有状态，调用方持有账号锁，不能把凭据或上游 URL 写到公开记录。
func storeStudioVideoState(key string, state *studioVideoState) error {
	raw, err := common.Marshal(state)
	if err != nil {
		return err
	}
	if err = storeStudioImage(key+".video-state", raw); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(key))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// resumeStudioVideo 只恢复已有任务号的查询，单账号锁和运行槽防止多个页面并发拉取或重复结算。
func resumeStudioVideo(owner int, key string, row *studioHistoryRecord) bool {
	lock := &historyLocks[owner%len(historyLocks)]
	lock.Lock()
	defer lock.Unlock()
	if _, exists := studioRuns.Load(key); exists {
		return true
	}
	raw, err := os.ReadFile(key + ".video-state")
	var state studioVideoState
	if err != nil || common.Unmarshal(raw, &state) != nil || !studioVideoTaskID.MatchString(state.TaskID) || state.Phase == "failed" || state.Phase == "review" || state.Phase == "conflict" || state.Phase == "expired" {
		return false
	}
	if state.Phase == "finished" {
		// 文件和完成凭据先于公开快照写盘。进程在两次写入之间退出时，
		// 直接从本地恢复展示，避免重新联网、扣费或把完成任务显示为中断。
		last := &row.Entries[len(row.Entries)-1]
		if !last.Complete || last.Video == "" {
			info, err := os.Stat(key + ".video")
			if err == nil && info.Size() > 0 {
				last.Video, last.Error, last.Complete = studioMediaPrefix+row.ID+"/video", "", true
				row.Running = false
				if storeStudioRecord(filepath.Dir(key), row) != nil {
					common.SysError("Unable to recover completed studio video")
				}
			}
		}
		return false
	}
	if state.RetryAfter > time.Now().Unix() {
		return false
	}
	select {
	case studioSlots <- struct{}{}:
	default:
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	worker := &studioWorker{cancel: cancel, video: true}
	studioRuns.Store(key, worker)
	go worker.executeVideo(ctx, owner, filepath.Dir(key), key, lock, row, nil, nil, nil, "", false)
	return true
}

// studioVideoSupply 每次联网前重新获取库存密钥。此适配器只支持已核实的星行源，禁止任意 URL 接收凭据。
func studioVideoSupply(channelID int) (string, error) {
	channel, err := model.GetChannelById(channelID, true)
	if err != nil || channel.Status != common.ChannelStatusEnabled {
		return "", retailprice.ErrAccess
	}
	base, err := url.Parse(channel.GetBaseURL())
	if err != nil || base.Scheme != "https" || base.Host != "aixingxing.pro" || base.User != nil || (base.Path != "" && base.Path != "/" && base.Path != "/v1") || base.RawQuery != "" || base.Fragment != "" {
		return "", retailprice.ErrAccess
	}
	return channel.SupplySecret(model.DB)
}

// studioVideoJSON 限制单次响应体并拒绝重定向，错误信息不携带请求头、密钥或供应商返回正文。
func studioVideoJSON(ctx context.Context, channelID int, method, path string, payload any, output any) (int, error) {
	secret, err := studioVideoSupply(channelID)
	if err != nil {
		return 0, err
	}
	var body []byte
	if payload != nil {
		body, err = common.Marshal(payload)
		if err != nil {
			return 0, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://aixingxing.pro"+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	response, err := studioVideoClient.Do(req)
	if err != nil {
		return 0, errors.New(videoUncertain)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return response.StatusCode, errors.New(videoUncertain)
	}
	if response.StatusCode != http.StatusOK || common.Unmarshal(raw, output) != nil {
		return response.StatusCode, errors.New(videoUncertain)
	}
	return response.StatusCode, nil
}

// submitStudioVideoEdit 将源文件流式编码到上游请求，避免同时在内存中保留原视频及其 base64 副本。
// 调用方负责关闭文件并在调用前持久化提交状态，网络异常不能触发自动重发。
func submitStudioVideoEdit(ctx context.Context, channelID int, modelName, prompt string, source *os.File, operation string, duration int, output any) (int, error) {
	secret, err := studioVideoSupply(channelID)
	if err != nil {
		return 0, err
	}
	info, err := source.Stat()
	if err != nil {
		return 0, err
	}
	fields, err := common.Marshal(gin.H{"model": modelName, "prompt": prompt})
	if err != nil {
		return 0, err
	}
	if operation == "extend" {
		fields, err = common.Marshal(gin.H{"model": modelName, "prompt": prompt, "duration": duration})
		if err != nil {
			return 0, err
		}
	}
	prefix := append(fields[:len(fields)-1], []byte(`,"video":{"url":"data:video/mp4;base64,`)...)
	suffix := []byte(`"}}`)
	reader, writer := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := writer.Write(prefix)
		if err == nil {
			encoder := base64.NewEncoder(base64.StdEncoding, writer)
			_, err = io.Copy(encoder, source)
			if closeErr := encoder.Close(); err == nil {
				err = closeErr
			}
		}
		if err == nil {
			_, err = writer.Write(suffix)
		}
		_ = writer.CloseWithError(err)
	}()
	// 上游提前结束或请求取消时先解除写入阻塞，再等待编码协程退出，才能安全关闭源文件。
	defer func() {
		_ = reader.Close()
		<-done
	}()
	endpoint := "https://aixingxing.pro/xai/v1/videos/edits"
	if operation == "extend" {
		endpoint = "https://aixingxing.pro/xai/v1/videos/extensions"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, reader)
	if err != nil {
		return 0, err
	}
	req.ContentLength = int64(len(prefix)) + int64(base64.StdEncoding.EncodedLen(int(info.Size()))) + int64(len(suffix))
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	response, err := studioVideoClient.Do(req)
	if err != nil {
		return 0, errors.New(videoUncertain)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || response.StatusCode != http.StatusOK || common.Unmarshal(raw, output) != nil {
		return response.StatusCode, errors.New(videoUncertain)
	}
	return response.StatusCode, nil
}

// recoverRetailRequest 将同一调度页里的视频订单交给持久化任务恢复，普通同步请求沿用日志恢复。
func recoverRetailRequest(ctx context.Context, id string) (string, error) {
	runID, video := strings.CutPrefix(id, "studio-video/")
	if !video {
		return model.RecoverRetailRelay(ctx, id, service.PriceHistoricalRetailBill)
	}
	if !historyID(runID) || runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return "skipped", nil
	}
	var charge model.RetailCharge
	if err := model.DB.WithContext(ctx).First(&charge, "id = ?", id).Error; err != nil {
		return "failed", err
	}
	if charge.UserID <= 0 || charge.Status != "reserved" && charge.Status != "settled" {
		return "skipped", nil
	}
	dir := filepath.Join(studioHistoryRoot(), strconv.Itoa(charge.UserID))
	key := filepath.Join(dir, runID)
	lock := &historyLocks[charge.UserID%len(historyLocks)]
	lock.Lock()
	if _, active := studioRuns.Load(key); active {
		lock.Unlock()
		return "skipped", nil
	}
	select {
	case studioSlots <- struct{}{}:
	default:
		lock.Unlock()
		return "skipped", nil
	}
	workerContext, cancel := context.WithCancel(ctx)
	worker := &studioWorker{cancel: cancel, video: true}
	studioRuns.Store(key, worker)
	lock.Unlock()
	worker.executeVideo(workerContext, charge.UserID, dir, key, lock, &studioHistoryRecord{ID: runID}, nil, nil, nil, "", true)
	var current model.RetailCharge
	if err := model.DB.WithContext(ctx).Select("status").First(&current, "id = ?", id).Error; err != nil {
		return "failed", err
	}
	switch {
	case current.Status == "refunded":
		return "released", nil
	case current.Status == "settled" && charge.Status == "reserved":
		return "settled", nil
	default:
		return "skipped", nil
	}
}

// executeVideo 将一次生成与一笔预留绑定。后台只查已受理的任务，单轮最多查一次，上游结果不明确时保留预留。
func (w *studioWorker) executeVideo(ctx context.Context, owner int, dir, key string, lock *sync.Mutex, row *studioHistoryRecord, video *retailprice.VideoRequest, imgs *studioVideoImages, source *os.File, operation string, background bool) {
	if source != nil {
		defer source.Close()
	}
	defer func() {
		w.cancel()
		lock.Lock()
		studioRuns.Delete(key)
		lock.Unlock()
		<-studioSlots
	}()
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		// 页面、后台和使用同一存储的进程共用此执行锁。锁文件不得在待结算时删除。
		f, err := os.OpenFile(key+".video-lock", os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return
		}
		defer f.Close()
		if !model.TryRetailExecutionLock(f) {
			return
		}
	}
	var state studioVideoState
	if background {
		// 持锁后再读状态，避免旧快照覆盖刚落盘的完成或退款结果。
		raw, err := os.ReadFile(key + ".video-state")
		if err != nil || common.Unmarshal(raw, &state) != nil || state.RetryAfter > time.Now().Unix() {
			return
		}
		switch state.Phase {
		case "prepared", "accepted", "review", "completed", "refund_pending":
		case "settled":
			if state.Logged {
				return
			}
		default:
			return
		}
		if ctx.Err() != nil {
			return
		}
		f, err := os.Open(key + ".record")
		if err != nil {
			return
		}
		reader := bufio.NewReader(f)
		head, err := readStudioHistoryHead(reader)
		id := row.ID
		decodeErr := common.DecodeJson(reader, row)
		_ = f.Close()
		if err != nil || decodeErr != nil || head.ID != id || row.ID != id || row.Mode != "video" || len(row.Entries) == 0 {
			return
		}
	}
	var runErr error
	saveHistory := true
	last := &row.Entries[len(row.Entries)-1]
	chargeID := "studio-video/" + row.ID
	save := func() error { lock.Lock(); defer lock.Unlock(); return storeStudioVideoState(key, &state) }
	defer func() {
		if recover() != nil {
			runErr = errors.New(videoUncertain)
		}
		if !saveHistory {
			return
		}
		if runErr != nil {
			last.Error = runErr.Error()
			last.Complete = false
		} else {
			last.Error = ""
			last.Complete = true
		}
		row.Running = false
		row.UpdatedAt = time.Now().UnixMilli()
		lock.Lock()
		if storeStudioRecord(dir, row) != nil {
			common.SysError("Unable to finalize studio video")
		}
		lock.Unlock()
	}()
	if video != nil {
		token, err := model.RetailStudioToken(owner, true, row.Product)
		if err != nil {
			runErr = common.NewMessage("Unable to load retail pricing")
			return
		}
		state.TokenID = token.Id
		group, err := model.RetailTokenGroup(owner, token.Id)
		if err != nil {
			runErr = common.NewMessage("Unable to load retail pricing")
			return
		}
		state.Group = group
		eligible, err := model.RetailSupplyIDs(group)
		if err != nil {
			runErr = common.NewMessage("Unable to load retail pricing")
			return
		}
		quote, err := model.RetailVideoQuote(owner, token.Id, last.Model, *video, eligible, row.Product)
		if err != nil || quote == nil || len(quote.Channels) == 0 {
			runErr = common.NewMessage("Unable to load retail pricing")
			return
		}
		state.Quote, state.ChannelID, state.Phase = *quote, quote.Channels[0], "prepared"
		state.Editing = source != nil && operation != "extend"
		state.Extending = source != nil && operation == "extend"
		if source != nil && state.Quote.VideoModel != "grok-imagine-video" {
			runErr = common.NewMessage("Unable to load retail pricing")
			return
		}
		if _, err = studioVideoSupply(state.ChannelID); err != nil {
			runErr = common.NewMessage("Unable to load retail pricing")
			return
		}
		if err = save(); err != nil {
			runErr = errors.New(videoUncertain)
			return
		}
		if _, err = model.ReservePricedRetailCharge(chargeID, owner, token.Id, quote); err != nil {
			// 预留没有成功，也没有提交上游，移除准备状态使失败记录可以正常删除。
			lock.Lock()
			_ = removeStudioMedia(key + ".video-state")
			lock.Unlock()
			runErr = common.NewMessage("Unable to reserve retail funds")
			return
		}
		// 钱包转换会把预留金额向上取整，恢复凭据必须保存实际预留后的冻结报价。
		state.Quote = *quote
		// 必须先提交状态再发 HTTP。崩溃发生在这两步之间时宁可人工核对，也不能再发一次付费请求。
		state.Phase = "submitting"
		if err = save(); err != nil {
			// 尚未执行 HTTP，可以确定没有付费任务，安全退回本次预留。
			if model.ChangeRetailCharge(chargeID, owner, state.TokenID, 0, "refunded") == nil {
				state.Phase = "failed"
				_ = save()
			}
			runErr = errors.New(videoUncertain)
			return
		}
		var accepted struct {
			RequestID string `json:"request_id"`
		}
		var status int
		if source != nil {
			status, err = submitStudioVideoEdit(ctx, state.ChannelID, state.Quote.VideoModel, last.Prompt, source, operation, video.Duration, &accepted)
		} else {
			status, err = studioVideoJSON(ctx, state.ChannelID, http.MethodPost, "/xai/v1/videos/generations", imgs.payload(state.Quote.VideoModel, last.Prompt, video), &accepted)
		}
		if err != nil || !studioVideoTaskID.MatchString(accepted.RequestID) {
			// 仅明确拒绝的请求退预留，超时、5xx、无任务号的成功响应都可能已被上游受理。
			if status == 400 || status == 401 || status == 403 || status == 404 || status == 422 {
				state.Phase = "refund_pending"
				_ = save()
				if model.ChangeRetailCharge(chargeID, owner, state.TokenID, 0, "refunded") == nil {
					state.Phase = "failed"
					_ = save()
				}
			}
			runErr = errors.New(videoUncertain)
			return
		}
		state.TaskID, state.Phase = accepted.RequestID, "accepted"
		if save() != nil {
			runErr = errors.New(videoUncertain)
			return
		}
	} else {
		raw, err := os.ReadFile(key + ".video-state")
		if err != nil || common.Unmarshal(raw, &state) != nil || state.Phase != "prepared" && state.Phase != "refund_pending" && !studioVideoTaskID.MatchString(state.TaskID) {
			runErr = errors.New(videoUncertain)
			return
		}
		// 页面在后台执行期间可能拿到旧快照。终态在锁内复核，避免改写已经完成的历史。
		if state.Phase == "finished" || state.Phase == "failed" || state.Phase == "expired" {
			saveHistory = false
			return
		}
		var charge model.RetailCharge
		var frozen retailprice.Quote
		if err := model.DB.WithContext(ctx).First(&charge, "id = ? AND user_id = ? AND token_id = ?", chargeID, owner, state.TokenID).Error; err != nil ||
			common.UnmarshalJsonStr(charge.PriceSnapshot, &frozen) != nil || frozen.Video == nil || frozen.Model.Kind != "video" ||
			frozen.Version != charge.PricingVersion || frozen.WalletCNYPerUnit != charge.WalletCNYPerUnit || frozen.Version != state.Quote.Version || frozen.VideoModel != state.Quote.VideoModel || !slices.Contains(frozen.Channels, state.ChannelID) {
			runErr = errors.New(videoUncertain)
			return
		}
		if charge.Status == "refunded" {
			// 人工核账或上一次重试可能已释放钱包。终态优先，不允许同单再次产生消费。
			state.Phase = "failed"
			runErr = errors.New(videoRefunded)
			_ = save()
			return
		}
		if charge.Status != "reserved" && (charge.Status != "settled" || state.Phase != "completed" && state.Phase != "settled") {
			saveHistory = false
			return
		}
		state.Quote = frozen
	}
	state.RetryAfter = time.Now().Add(time.Minute).Unix()
	if save() != nil {
		runErr = errors.New(videoUncertain)
		return
	}
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		var result struct {
			Status string `json:"status"`
			Video  struct {
				Duration          json.Number `json:"duration"`
				URL               string      `json:"url"`
				RespectModeration *bool       `json:"respect_moderation"`
			} `json:"video"`
		}
		// 已完成任务可能从上游过期。使用落盘的完成事实恢复结算与下载，不能重新生成或退款。
		if state.Phase == "refund_pending" || state.Phase == "prepared" {
			// 已确认失败或尚未派发的任务可重复尝试退款。状态先落盘，重启后无需再次查询上游。
			if err := model.ChangeRetailCharge(chargeID, owner, state.TokenID, 0, "refunded"); err != nil {
				runErr = errors.New(videoReview)
				return
			}
			state.Phase = "failed"
			_ = save()
			runErr = errors.New(videoRefunded)
			return
		} else if state.Phase == "settled" || state.Phase == "completed" {
			result.Status = "done"
			result.Video.Duration = json.Number(state.DurationExact)
			if result.Video.Duration == "" {
				result.Video.Duration = json.Number(strconv.Itoa(state.Duration))
			}
		} else {
			_, err := studioVideoJSON(ctx, state.ChannelID, http.MethodGet, "/xai/v1/videos/"+state.TaskID, nil, &result)
			if err != nil {
				runErr = errors.New(videoPending)
				return
			}
		}
		switch result.Status {
		case "done":
			if !studioVideoSeconds.MatchString(result.Video.Duration.String()) {
				runErr = errors.New(videoUncertain)
				return
			}
			duration, err := decimal.NewFromString(result.Video.Duration.String())
			if err != nil || !duration.IsPositive() || state.Quote.Video == nil {
				runErr = errors.New(videoUncertain)
				return
			}
			state.DurationExact = duration.String()
			state.Phase = "completed"
			if save() != nil {
				runErr = errors.New(videoUncertain)
				return
			}
			// 星行编辑样本按向上取整的秒数结算；旧生成任务维持原有整数秒结算。
			if state.Editing {
				duration = duration.Ceil()
			}
			// 续写返回总时长，上游只按追加秒数收费。冻结报价持久化了追加秒数，恢复时也使用同一值。
			if state.Extending {
				duration = decimal.NewFromInt(int64(state.Quote.Video.Duration))
			}
			amount, err := state.Quote.ChargeVideoDuration(duration)
			if err != nil {
				runErr = errors.New(videoUncertain)
				return
			}
			quota, _, err := model.RetailCNYQuota(amount, state.Quote.WalletCNYPerUnit)
			if err != nil || model.ChangeRetailCharge(chargeID, owner, state.TokenID, quota, "settled") != nil {
				runErr = errors.New(videoUncertain)
				return
			}
			state.Phase = "settled"
			// 独立日志库与钱包无法共享事务。先按稳定请求号写日志，再保存标记，
			// 恢复时查重，可重试日志库故障且不会因两次写入之间崩溃丢失消费日志。
			if !state.Logged {
				other := model.NewLogOther()
				other.SetPublic("video_duration", json.Number(state.DurationExact))
				if state.Extending {
					other.SetPublic("video_extension_seconds", state.Quote.Video.Duration)
				}
				other.SetPublic("video_resolution", state.Quote.Video.Resolution)
				other.SetPublic("retail_charge_cny", amount.String())
				other.SetAdmin("studio_run_id", row.ID)
				other.SetAdmin("upstream_task_id", state.TaskID)
				if err := model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{UserId: owner, LogType: model.LogTypeConsume, ChannelId: state.ChannelID, ModelName: last.Model, Quota: quota, TokenId: state.TokenID, Group: state.Group, Other: other, RequestId: chargeID, UpstreamRequestId: state.TaskID}); err != nil {
					runErr = errors.New(videoUnavailable)
					return
				}
				// 日志已写成功才清除钱包里的补记标记。若此处失败，下一轮按订单号查重。
				if err := model.DB.WithContext(ctx).Model(&model.RetailCharge{}).Where("id = ? AND user_id = ? AND status = ? AND video_log_pending = ?", chargeID, owner, "settled", true).UpdateColumn("video_log_pending", false).Error; err != nil {
					runErr = errors.New(videoUnavailable)
					return
				}
				state.Logged = true
				if save() != nil {
					runErr = errors.New(videoUncertain)
					return
				}
			}
			if background {
				// 结算只需完成凭据。制品由页面按需下载，后台扫描不占用下载带宽或重取付费任务。
				saveHistory = false
				return
			}
			if err = storeStudioVideoFile(ctx, key, state.ChannelID, state.TaskID); err != nil {
				_ = save()
				runErr = errors.New(videoUnavailable)
				return
			}
			last.Video = studioMediaPrefix + row.ID + "/video"
			state.Phase = "finished"
			if save() != nil {
				runErr = errors.New(videoUnavailable)
			}
			return
		case "failed":
			// 失败但已有制品、时长或审核拦截记录时不能据此免单。保留原始预留供对账。
			duration := result.Video.Duration.String()
			if result.Video.URL != "" || strings.Trim(duration, "0.") != "" || result.Video.RespectModeration != nil && !*result.Video.RespectModeration {
				state.Phase = "conflict"
				_ = save()
				runErr = errors.New(videoReview)
				return
			}
			// 明确失败、没有可计费结果的客户请求按零元结束，释放已冻结的预留。
			state.Phase = "refund_pending"
			if save() != nil {
				runErr = errors.New(videoReview)
				return
			}
			continue
		case "expired":
			// 上游已过期不能证明没有生成。保留冻结凭据供核对。
			state.Phase = "expired"
			_ = save()
			runErr = errors.New(videoReview)
			return
		}
		if background {
			// 仍在执行时只更新查单时间，避免每轮扫描刷新工作台记录。
			saveHistory = false
			return
		}
		select {
		case <-ctx.Done():
			runErr = errors.New(videoPending)
			return
		case <-ticker.C:
		}
	}
}

// storeStudioVideoFile 从已受理任务的制品列表取得访问地址，只把验证后的 MP4 原子写入私有目录。
// 任务状态中的旧视频地址不能用于下载。访问凭证仅在本次请求内使用，不写入历史、恢复状态或错误。
func storeStudioVideoFile(ctx context.Context, key string, channelID int, taskID string) error {
	if !studioVideoTaskID.MatchString(taskID) {
		return errors.New(videoUnavailable)
	}
	var listing struct {
		TaskID    string                 `json:"task_id"`
		Artifacts []taskArtifactResponse `json:"artifacts"`
	}
	_, err := studioVideoJSON(ctx, channelID, http.MethodGet, "/v1/tasks/"+taskID+"/artifacts", nil, &listing)
	if err != nil || listing.TaskID != taskID {
		return errors.New(videoUnavailable)
	}
	var artifact taskArtifactResponse
	for _, item := range listing.Artifacts {
		if item.Type == "video" && item.MimeType == "video/mp4" && taskArtifactKeyPattern.MatchString(item.Key) {
			artifact = item
			break
		}
	}
	target, err := url.Parse(artifact.ContentURL)
	if err != nil || target.User != nil || target.Fragment != "" {
		return errors.New(videoUnavailable)
	}
	if target.IsAbs() && (target.Scheme != "https" || target.Host != "aixingxing.pro") {
		return errors.New(videoUnavailable)
	}
	if target.Host != "" && target.Host != "aixingxing.pro" {
		return errors.New(videoUnavailable)
	}
	// 只允许当前任务的制品内容路由，防止供应商异常响应把库存密钥或访问凭证带到其他位置。
	expectedPath := "/v1/tasks/" + taskID + "/artifacts/" + artifact.Key + "/content"
	if artifact.Key == "" || target.Path != expectedPath || target.RawPath != "" {
		return errors.New(videoUnavailable)
	}
	secret, err := studioVideoSupply(channelID)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://aixingxing.pro"+target.RequestURI(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	response, err := studioVideoClient.Do(req)
	if err != nil {
		return errors.New(videoUnavailable)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New(videoUnavailable)
	}
	file, err := os.CreateTemp(filepath.Dir(key), "video-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	size, err := io.Copy(file, io.LimitReader(response.Body, (76<<20)+1))
	if err != nil || size == 0 || size > 76<<20 {
		return errors.New(videoUnavailable)
	}
	var signature [512]byte
	count, err := file.ReadAt(signature[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if http.DetectContentType(signature[:count]) != "video/mp4" {
		return errors.New(videoUnavailable)
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), key+".video")
}
