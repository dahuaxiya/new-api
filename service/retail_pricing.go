package service

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
)

// PrepareRetailPricing 在旧计费流程预扣前为零售请求创建人民币报价和预留。
// 映射后按目标模型的价格、工具费和容量校验，原名仅用于复核用户选择。
// 只有从未发布过的价表才允许回退到旧计费，已发布价表暂停后继续拦截。
// Chat 看图能力按本次报价的实际模型判断，不能从用户提交的别名推断。
// @param c 已完成工作台或密钥认证的转发上下文。
// @param info 本次转发的模型、账号和计费状态。
// @return 是否接管请求计费和是否因价格、线路或请求参数而拒绝。
func PrepareRetailPricing(c *gin.Context, info *relaycommon.RelayInfo) (bool, *types.NewAPIError) {
	if !c.GetBool("retail_request") {
		return false, nil
	}
	book, version, err := model.GetRetailPriceBook()
	source := c.GetString(retailMappingSourceKey)
	c.Set("retail_diagnostic_price_version", version)
	if err != nil {
		return true, retailRejection(c, "pricing", "price_book_load", err)
	}
	if !book.Enabled {
		if source != "" || version > 0 || info.RelayFormat == types.RelayFormatGemini || c.GetString("retail_responses_utility") != "" || c.Request.URL.Path == "/v1/images/generations" || c.Request.URL.Path == "/v1/images/edits" {
			return true, retailRejection(c, "pricing", "price_book_disabled", retailprice.ErrExpired)
		}
		return false, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return true, retailRejection(c, "storage", "body_storage", err)
	}
	reader, err := storage.NewReader()
	if err != nil {
		return true, retailRejection(c, "storage", "body_reader", err)
	}
	limit := retailBodyLimit(c.Request.URL.Path)
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	_ = reader.Close()
	if err == nil && int64(len(raw)) > limit {
		return true, retailRejection(c, "input", "body_too_large", retailFieldError{"body_too_large", "body"})
	}
	if err != nil {
		return true, retailRejection(c, "storage", "body_read", err)
	}
	// 保留客户端原始存储决定，渠道改写 store 不能为本地保留内容提供授权。
	store := gjson.GetBytes(raw, "store")
	c.Set("retail_client_store", store.Type == gjson.True)
	c.Set("retail_client_no_store", store.Type == gjson.False)
	// 首次查价仅辨认商品与模型，不应把本地占位数写成客户的输出限制。
	output := uint(1)
	outputField := ""
	switch req := info.Request.(type) {
	case *dto.GeneralOpenAIRequest:
		if req.MaxTokens != nil {
			output, outputField = *req.MaxTokens, "max_tokens"
		}
		// 同时声明两个上限时，报价沿用较大值，错误也要指向决定该值的字段。
		if req.MaxCompletionTokens != nil && (outputField == "" || *req.MaxCompletionTokens >= output) {
			output, outputField = *req.MaxCompletionTokens, "max_completion_tokens"
		}
		if req.N != nil && *req.N != 1 {
			return true, retailRejection(c, "input", "candidate_count", retailFieldError{"candidate_count", "n"})
		}
	case *dto.OpenAIResponsesRequest:
		if req.MaxOutputTokens != nil {
			output, outputField = *req.MaxOutputTokens, "max_output_tokens"
		}
	case *dto.GeminiChatRequest:
		if req.GenerationConfig.MaxOutputTokens != nil {
			output, outputField = *req.GenerationConfig.MaxOutputTokens, "generationConfig.maxOutputTokens"
		}
	case *dto.ImageRequest:
		output = 1 // MakeQuote replaces this with the verified image output bound.
	case *dto.ClaudeRequest:
		if req.MaxTokens != nil {
			output, outputField = *req.MaxTokens, "max_tokens"
		}
	default:
		return true, retailRejection(c, "pricing", "request_format", retailprice.ErrConfig)
	}
	if output == 0 || output > retailprice.SiteOutputLimit {
		// 此时还没查模型价表，只能诊断本站的取值范围，不能归因为模型或钱包。
		return true, retailRejection(c, "input", "output_token_range", &retailOutputLimitError{outputField, output, retailprice.SiteOutputLimit})
	}
	ids, err := model.RetailSupplyIDs(info.UsingGroup)
	if err != nil {
		return true, retailRejection(c, "pricing", "supply_lookup", err)
	}
	quote, err := model.RetailQuote(info.UserId, info.TokenId, info.OriginModelName, int(output), ids, c.GetString("retail_studio_product"))
	if err != nil || quote == nil {
		return true, retailQuoteRejection(c, "initial_quote", err, outputField, output)
	}
	explicitOutput := outputField != ""
	clientLimit := 0
	if explicitOutput {
		clientLimit = int(output)
	} else if quote.EstimatedTextHold {
		// 分组 Key 按输入预留；未声明上限时只用模型容量校验账单，出站保留供应商默认值。
		output = uint(quote.Model.MaxOutput)
	} else {
		// 旧预算 Key 未声明输出时，为常见的长回答预留 4K；模型容量更小时仍按模型上限。
		// 这里不放宽客户指定的上限，也不改变分组 Key 仅按输入预扣的约定。
		output = uint(min(4096, quote.Model.MaxOutput))
	}
	responses := c.Request.URL.Path == "/v1/responses"
	if responses {
		// Read the selected route before reserving: rejecting only after dispatch leaves a wallet hold.
		channelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
		limited := limitedResponsesRoute(book, channelID, quote.ProductID, info.OriginModelName)
		fastGroup := limited && book.RegisteredGroups()[channelID] == "GPT-UltraFast"
		magpieProbe := limited && isMagpieResponsesProbe(raw)
		channelType := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
		native := channelType == constant.ChannelTypeOpenAI || channelType == constant.ChannelTypeCodex
		if c.GetBool("retail_client_discovery") && (channelType == constant.ChannelTypeAnthropic || channelType == constant.ChannelTypeGemini) {
			// 这两种适配器无法回传原生发现的调用和结果，在预留前告知客户端。
			return true, retailRejection(c, "input", "native_discovery_route", responsesParameterError("tools", "客户端工具发现需要支持原生 Responses 的线路。"))
		}
		serialLite := limited && native && c.GetBool("retail_codex_lite") && gjson.GetBytes(raw, "parallel_tool_calls").Type == gjson.False && retailClientOnlyCatalog(gjson.GetBytes(raw, "tools"))
		if apiErr := validateResponsesContract(raw, limited, magpieProbe, quote.Model.MaxOutput, fastGroup, serialLite); apiErr != nil {
			return true, retailRejection(c, "input", "responses_parameter", apiErr)
		}
		c.Set("retail_serial_client_tools", serialLite)
		tier := gjson.GetBytes(raw, "service_tier").Str
		if fastGroup && (tier == "priority" || tier == "ultrafast") {
			// 优先级是供货 Key 的能力，出站必须保持同一高速组，不能降到普通组。
			c.Set("retail_fast_channel", channelID)
			c.Header("X-Luobo-Service-Tier", "ultrafast")
		}
		if magpieProbe || limited && gjson.GetBytes(raw, "max_output_tokens").Int() == int64(quote.Model.MaxOutput) {
			// 此线路使用模型上限结算。显式值不代表上游执行了独立的截断。
			c.Header("X-Luobo-Output-Limit", "best-effort")
		}
		if !explicitOutput && (limited || c.GetString("retail_responses_utility") == "compact") {
			// 无法约束输出的线路以模型上限校验实报用量；输出上限不参与分组文本的输入预扣。
			output = uint(quote.Model.MaxOutput)
		}
		c.Set("retail_limited_responses", limited)
	}
	_, imageRequest := info.Request.(*dto.ImageRequest)
	if imageRequest != (quote.Model.Kind == "image") {
		return true, retailRejection(c, "pricing", "model_kind", retailprice.ErrConfig)
	}
	// 在入站阶段登记经过检查的内嵌图片。出站只消费这份清单，不重新信任转换后的数据。
	if !imageRequest && !HasStudioVision(c.Request) {
		path := c.Request.URL.Path
		visionChannel := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
		pictures, err := retailRequestPictures(raw, path, func() (bool, error) {
			// 同一个对外别名可映射到不同模型，即使渠道没有单独登记，也要查实际模型能力。
			_, mapped := retailDispatchModels(book, quote.ProductID, visionChannel, quote.Model.ID)
			setting, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
			allowed, err := allowRetailChatImages(mapped, setting.RetailChatImageModels)
			if err != nil {
				// An unavailable capability store must not leak database errors or allow dispatch.
				return false, retailprice.ErrConfig
			}
			return allowed, nil
		})
		if err != nil {
			return true, retailRejection(c, "input", "register_media", err)
		}
		if len(pictures) > 0 {
			c.Request = c.Request.WithContext(WithStudioVision(c.Request.Context(), pictures))
			if path == "/v1/chat/completions" {
				c.Set("retail_chat_image_channel", visionChannel)
			}
		}
	}
	if err := validateRetailRequest(c, raw, quote.Model.Kind, c.Request.URL.Path, false); err != nil {
		return true, retailRejection(c, "input", "request_contract", err)
	}
	if c.GetBool("retail_client_discovery") {
		signature, err := retailDiscoverySignature(raw)
		if err != nil {
			return true, retailRejection(c, "input", "client_discovery_catalog", err)
		}
		c.Set("retail_client_discovery_signature", signature)
	}
	// 内嵌参考图经过协议转换与渠道参数覆盖，必须在出站前核对原顺序及内容。
	if c.Request.URL.Path == "/v1/images/edits" && studioReferencePath(c.Request, true) == "" {
		c.Set("retail_edit_references", retailEditDigests(raw))
	}
	// Counting is mandatory for a guarded request, even when the legacy global estimate switch is off.
	meta := info.Request.GetTokenCountMeta()
	tokens, err := CountRequestToken(c, meta, info)
	if denied := retailInputEstimateRejection(c, "input", tokens, err, quote); denied != nil {
		return true, denied
	}
	var replay []string
	if responses {
		replay = retailReplayContents(raw)
	}
	// 出站时核对密文历史是否完整。密文校验独立于计费方式。
	if len(replay) > 0 {
		c.Set("retail_response_replay", replay)
	}
	if quote.EstimatedTextHold {
		// 仅有历史引用时可能没有明文 token，以一个输入 token 作为最小估算。
		tokens = max(1, tokens)
	} else if c.Request.URL.Path == "/v1/images/edits" || len(replay) > 0 || c.GetString("retail_previous_response") != "" {
		tokens = quote.Model.InputTokenLimit()
		if quote.InputLimit > 0 {
			tokens = min(tokens, quote.InputLimit)
		}
	}
	quote, err = model.RetailQuoteWithInput(info.UserId, info.TokenId, info.OriginModelName, int(output), tokens, ids, c.GetString("retail_studio_product"))
	if err != nil || quote == nil {
		return true, retailQuoteRejection(c, "input_quote", err, outputField, output)
	}
	// 只有最终报价进入预扣事务，必须在这里绑定本次选路读取的策略版本。
	quote.MappingSource = source
	quote.MappingRevision = c.GetInt64(retailMappingRevisionKey)
	quote.ClientOutputLimit = clientLimit
	if imageRequest != (quote.Model.Kind == "image") {
		return true, retailRejection(c, "pricing", "quoted_model_kind_changed", retailprice.ErrConfig)
	}
	if quote.InputLimit > 0 && tokens > quote.InputLimit {
		return true, retailInputEstimateRejection(c, "pricing", tokens, nil, quote)
	}
	if quote.EstimatedTextHold {
		// 与普通 New API 相同，倍率只调整输入预扣，最终的官方单价和工具费不变。
		multiplier, err := operation_setting.InputPreConsumeMultiplier()
		if err != nil {
			return true, retailRejection(c, "pricing", "hold_multiplier", retailprice.ErrConfig)
		}
		base, err := retailprice.Amount(quote.ReservedCNY)
		if err != nil {
			return true, retailRejection(c, "pricing", "hold_amount", err)
		}
		quote.ReservedCNY = base.Mul(decimal.NewFromFloat(multiplier)).RoundCeil(8).String()
	}
	info.SetEstimatePromptTokens(tokens)
	// 渠道覆盖发生在预留之后；不能把客户端明确指定的一次误认为可省略的默认值。
	if cap := gjson.GetBytes(raw, "max_tool_calls"); cap.Exists() {
		c.Set("retail_explicit_tool_cap", cap.Raw)
	}
	for _, tool := range []string{dto.BuildInToolImageGeneration, dto.BuildInToolWebSearch} {
		limit, err := retailToolLimit(raw, c.Request.URL.Path, tool)
		if err != nil {
			return true, retailRejection(c, "input", "tool_limit", err)
		}
		if limit > 0 {
			price := operation_setting.GetToolPriceForModel(tool, info.OriginModelName)
			if err := freezeRetailTool(quote, tool, price, limit); err != nil {
				return true, retailRejection(c, "pricing", "tool_price", err)
			}
		}
	}
	estimate := quote.ReservedCNY
	quote.RelayOwner = c.GetString("retail_relay_owner")
	reserve := func() (int, error) {
		return model.ReservePricedRetailChargeWithTrust(info.RequestId, info.UserId, info.TokenId, quote, !info.ForcePreConsume)
	}
	var quota int
	if value, ok := c.Get(probeSlotKey); ok {
		// 仅在本站预扣被拒、上游尚未收到请求时排队。供应商返回的 402 不能视作余额不足而重发。
		quota, err = value.(*probeSlot).reserve(c.Request.Context(), reserve)
	} else {
		quota, err = reserve()
	}
	if err != nil {
		return true, retailRejection(c, "wallet", "reserve_charge", err)
	}
	info.RetailQuote = quote
	info.TieredBillingSnapshot = nil
	info.PriceData = hosttypes.PriceData{QuotaToPreConsume: quota, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
	session := &BillingSession{retail: true, trusted: quota == 0 && estimate != "0", relayInfo: info, funding: &WalletFunding{userId: info.UserId}, preConsumedQuota: quota}
	info.Billing = session
	session.syncRelayInfo()
	c.Set("retail_price_guard", true)
	return true, nil
}

// retailPriceError exposes stable non-retryable codes without exposing supplier costs or database errors.
func retailPriceError(err error) *types.NewAPIError {
	// 钱包或 Key 额度不足是可预期的预扣失败，不能误报成价表不可用。
	if errors.Is(err, model.ErrRetailQuota) {
		return types.WithOpenAIError(types.OpenAIError{Type: "insufficient_quota", Code: "insufficient_quota", Message: "可用余额或 Key 额度不足以预留本次请求的费用。"}, http.StatusPaymentRequired, types.ErrOptionWithSkipRetry())
	}
	code := "retail_price_unavailable"
	for _, known := range []error{retailprice.ErrAccess, retailprice.ErrCap, retailprice.ErrBudget, retailprice.ErrExpired, retailprice.ErrConfig, model.ErrRetailPriceConflict} {
		if errors.Is(err, known) {
			code = known.Error()
			break
		}
	}
	return types.NewErrorWithStatusCode(errors.New(code), types.ErrorCode(code), http.StatusForbidden, types.ErrOptionWithSkipRetry())
}

// retailDispatchOriginMatches 核对实际转发目的地与采购来源。旧星行绑定沿用固定域名，自定义来源只信任已保存的站点。
func retailDispatchOriginMatches(book retailprice.Book, channel int, destination *url.URL) bool {
	origin := ""
	if site := book.RateSiteByChannel[channel]; site != 0 {
		origin = retailprice.RateFeedOrigin(book.SiteFeeds[site].URL)
	} else if slices.ContainsFunc(book.GroupBindings, func(b retailprice.GroupBinding) bool { return b.ChannelID == channel }) {
		origin = "https://aixingxing.pro"
	} else {
		return true
	}
	return origin != "" && destination != nil && destination.Scheme == "https" && destination.User == nil && strings.EqualFold("https://"+destination.Host, origin)
}

// retailDispatchModels resolves the rate source and the exact upstream model bound by this product's route.
// A missing route returns an empty model so neither image admission nor dispatch can use a guessed alias.
func retailDispatchModels(book retailprice.Book, productID string, channelID int, modelID string) (int, string) {
	for _, product := range book.Products {
		if product.ID == productID {
			for _, route := range product.Routes {
				if route.ChannelID == channelID {
					return product.RateSourceChannelID, route.Models[modelID]
				}
			}
			return product.RateSourceChannelID, ""
		}
	}
	return 0, ""
}

// GuardRetailUpstream validates the final serialized body after model/parameter overrides, immediately before I/O.
// Rates must still support the original sale quote; publishing a new version never reprices this request.
// 出站时再次验证实际模型能力和渠道，避免参数覆盖或协议转换绕开图片检查。
// 搜索按最终出站协议校验工具与预算，允许所有渠道类型转发已报价的搜索工具。
func GuardRetailUpstream(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	if c.GetBool("retail_client_discovery") && !strings.HasSuffix(req.URL.Path, "/responses") {
		return responsesParameterError("tools", "客户端工具发现需要支持原生 Responses 的线路。")
	}
	quote := info.RetailQuote
	if quote == nil {
		// 已认证的历史引用只能走有最终凭据检查的计费路径。
		if c.GetString("retail_previous_response") != "" {
			return retailprice.ErrAccess
		}
		return nil
	}
	if quote.ValidUntil <= time.Now().Unix() || req.GetBody == nil {
		return retailprice.ErrExpired
	}
	if strings.Contains(strings.ToLower(req.Header.Get("anthropic-beta")), "fast") {
		return retailRejection(c, "dispatch", "unsupported_beta", retailprice.ErrConfig)
	}
	book, version, err := model.GetRetailPriceBook()
	if err != nil || !book.Enabled || version != quote.Version {
		return retailprice.ErrExpired
	}
	if !retailDispatchOriginMatches(book, info.ChannelId, req.URL) {
		return retailprice.ErrAccess
	}
	// First release disables automatic retries for guarded calls: failed procurement has unknown cost.
	if fast := c.GetInt("retail_fast_channel"); fast > 0 && (fast != info.ChannelId || book.RegisteredGroups()[info.ChannelId] != "GPT-UltraFast" || !limitedResponsesRoute(book, info.ChannelId, quote.ProductID, info.OriginModelName)) {
		return retailprice.ErrAccess
	}
	if info.RetryIndex > 0 {
		return retailprice.ErrUsage
	}
	ids, err := model.RetailSupplyIDs(info.UsingGroup)
	if err != nil || !slices.Contains(ids, info.ChannelId) {
		return retailprice.ErrAccess
	}
	fresh, err := model.RetailQuoteWithInput(info.UserId, info.TokenId, info.OriginModelName, quote.OutputLimit, quote.ReservedInputTokens, []int{info.ChannelId}, c.GetString("retail_studio_product"))
	// A publication between these reads invalidates dispatch, even if it lowers
	// prices. This keeps model mapping and tariff from different versions apart.
	if err != nil || fresh == nil || fresh.Version != version || fresh.ProductID != quote.ProductID || fresh.WalletCNYPerUnit != quote.WalletCNYPerUnit || len(fresh.Sale) != len(quote.Sale) {
		return retailprice.ErrExpired
	}
	for i, tier := range fresh.Sale {
		if tier.UpTo != quote.Sale[i].UpTo {
			return retailprice.ErrExpired
		}
		for j, raw := range tier.Prices.Values() {
			current, _ := retailprice.Amount(raw)
			accepted, _ := retailprice.Amount(quote.Sale[i].Prices.Values()[j])
			if current.GreaterThan(accepted) {
				return retailprice.ErrCap
			}
		}
	}
	rateSourceID, upstreamModel := retailDispatchModels(book, quote.ProductID, info.ChannelId, quote.Model.ID)
	if channelID := c.GetInt("retail_chat_image_channel"); channelID != 0 {
		// 只有这些出站协议会逐张核对已登记图片；更换渠道或转换成其他协议不能继承许可。
		path := req.URL.Path
		if channelID != info.ChannelId ||
			!retailChatImagePath(path) {
			return retailRejection(c, "dispatch", "chat_image_route_changed", retailprice.ErrAccess)
		}
		// Re-read the setting before I/O so an administrator can stop new dispatches without restarting.
		if allowed, err := allowRetailChatImages(upstreamModel, info.ChannelSetting.RetailChatImageModels); err != nil || !allowed {
			return retailRejection(c, "dispatch", "chat_image_route_changed", retailprice.ErrAccess)
		}
	}
	reader, err := req.GetBody()
	if err != nil {
		return err
	}
	limit := retailBodyLimit(c.Request.URL.Path)
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	_ = reader.Close()
	if err != nil {
		return retailRejection(c, "dispatch", "dispatch_body_read", retailprice.ErrConfig)
	}
	if int64(len(raw)) > limit {
		return retailRejection(c, "dispatch", "dispatch_body_too_large", retailprice.ErrConfig)
	}
	if !gjson.ValidBytes(raw) {
		return retailRejection(c, "dispatch", "dispatch_body_invalid_json", retailprice.ErrConfig)
	}
	if !checkRetailResponseOrigin(c, req, info, raw) {
		// 凭据在绑定后轮换，或出站协议无法表达该引用时，客户端可改为发送完整历史。
		if c.GetString("retail_previous_response") != "" {
			msg := i18n.T(c, i18n.MsgRetailStateUnsupported, map[string]any{"Field": "previous_response_id"})
			return types.NewOpenAIError(errors.New(msg), "previous_response_not_found", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		return retailprice.ErrAccess
	}
	// Gemini 零售只支持转换成已验证的 Chat 计费路径，原生 Gemini 用量未纳入此账本。
	if info.RelayFormat == types.RelayFormatGemini && !strings.HasSuffix(req.URL.Path, "/chat/completions") {
		return retailRejection(c, "dispatch", "gemini_endpoint", retailprice.ErrConfig)
	}
	reference := studioReferencePath(c.Request, c.Request.URL.Path == "/v1/images/edits")
	// Responses 搜索转为 Messages 时，按出站工具的 max_uses 核对原报价。
	claudeSearch := quote.SearchLimit > 0 && info.RelayFormat == types.RelayFormatOpenAIResponses && strings.HasSuffix(req.URL.Path, "/messages")
	if err := validateRetailRequest(c, raw, quote.Model.Kind, req.URL.Path, claudeSearch); err != nil {
		return retailRejection(c, "dispatch", "request_contract", err)
	}
	if declared := gjson.GetBytes(raw, `tools.#(type=="tool_search").execution`).Str == "client"; declared != c.GetBool("retail_client_discovery") {
		return retailRejection(c, "dispatch", "client_discovery_changed", retailprice.ErrConfig)
	}
	if expected, frozen := c.Get("retail_client_discovery_signature"); frozen {
		actual, err := retailDiscoverySignature(raw)
		if err != nil || expected != actual {
			return retailRejection(c, "dispatch", "client_discovery_changed", retailprice.ErrConfig)
		}
	}
	if original, ok := c.Get("retail_edit_references"); ok && !slices.Equal(original.([][sha256.Size]byte), retailEditDigests(raw)) {
		return retailRejection(c, "dispatch", "edit_references", retailprice.ErrConfig)
	}
	// 只有原生 Responses 能可靠传递这类历史。渠道覆盖参数或跨协议转换若增删、
	// 调换了密文，拒绝发单，避免静默丢上下文或在预留之外增加不可计数的输入。
	var outgoingReplay []string
	if strings.HasSuffix(req.URL.Path, "/responses") {
		outgoingReplay = retailReplayContents(raw)
	}
	if !slices.Equal(outgoingReplay, c.GetStringSlice("retail_response_replay")) {
		return retailRejection(c, "dispatch", "replay_changed", retailprice.ErrConfig)
	}
	if gjson.GetBytes(raw, "model").String() != upstreamModel || upstreamModel == "" {
		return retailprice.ErrAccess
	}
	if quote.Model.Kind != "image" {
		limitField := "max_tokens"
		if strings.HasSuffix(req.URL.Path, "/responses") {
			limitField = "max_output_tokens"
		} else if strings.HasSuffix(req.URL.Path, "/chat/completions") && gjson.GetBytes(raw, "max_completion_tokens").Exists() {
			limitField = "max_completion_tokens"
		}
		for _, field := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
			v := gjson.GetBytes(raw, field)
			if v.Exists() && (v.Type != gjson.Number || v.Float() < 1 || v.Float() > float64(quote.OutputLimit) || v.Float() != math.Trunc(v.Float())) {
				// 这里检查的是渠道转换后的正文，不能把改写错误报为用户金额不足。
				return retailRejection(c, "dispatch", "dispatch_output_limit", retailFieldError{"dispatch_output_limit", field})
			}
		}
		// 出站参数可能经过渠道覆盖。图片预算只授权原请求中的工具与调用次数。
		outgoingLimit, err := retailToolLimit(raw, req.URL.Path, dto.BuildInToolImageGeneration)
		if err != nil || outgoingLimit != quote.ImageToolLimit {
			return retailRejection(c, "dispatch", "image_tool_limit", retailprice.ErrConfig)
		}
		// 渠道类型不决定搜索能力；按最终协议核对已报价的工具和次数，避免转换丢失工具或超出预算。
		searchLimit, err := retailToolLimit(raw, req.URL.Path, dto.BuildInToolWebSearch)
		if err != nil || searchLimit != quote.SearchLimit {
			return retailRejection(c, "dispatch", "search_tool_limit", retailprice.ErrConfig)
		}
		outgoingLimit = max(outgoingLimit, searchLimit)
		setOutput := !gjson.GetBytes(raw, limitField).Exists()
		if quote.EstimatedTextHold && quote.ClientOutputLimit == 0 && (strings.HasSuffix(req.URL.Path, "/responses") || strings.HasSuffix(req.URL.Path, "/chat/completions")) {
			// 不向支持省略上限的 OpenAI 接口注入模型最大值；某些线路拒收该参数。
			setOutput = false
		}
		setTool := !claudeSearch && outgoingLimit > 0 && !gjson.GetBytes(raw, "max_tool_calls").Exists()
		// 渠道覆盖不能删改客户明确指定的次数；即使数值恰好等于默认预留也属于硬上限。
		if explicit := c.GetString("retail_explicit_tool_cap"); !claudeSearch && explicit != "" && outgoingLimit > 0 && gjson.GetBytes(raw, "max_tool_calls").Raw != explicit {
			return retailRejection(c, "dispatch", "tool_cap_changed", retailprice.ErrConfig)
		}
		// 最终线路决定搜索计数语义。Messages、生图和历史固定预算都不能继承按实计费。
		info.RetailSearchByUsage = setTool && quote.ActualTextUsage && quote.ImageToolLimit == 0 && searchLimit > 0 && info.RelayFormat == types.RelayFormatOpenAIResponses && strings.HasSuffix(req.URL.Path, "/responses")
		info.RetailSearchUnverified = false
		c.Set("retail_confirmed_partial_search", nil)
		c.Set("retail_search_stream_limit", 0)
		if info.RetailSearchByUsage {
			// 一次搜索是钱包预留量，不是客户端参数。JSON 和 SSE 都保持上游默认行为。
			setTool = false
		} else if setTool && quote.ImageToolLimit == 0 && searchLimit > 0 && c.GetBool("retail_limited_responses") && info.RelayFormat == types.RelayFormatOpenAIResponses && strings.HasSuffix(req.URL.Path, "/responses") {
			// The supplier rejects or ignores the injected cap. Inspect only a complete JSON result
			// or each native SSE event; the client has not requested a provider-side hard limit.
			c.Set("retail_search_stream_limit", searchLimit)
			setTool = false
		}
		if setTool && quote.ImageToolLimit == 0 && searchLimit > 0 && info.ChannelSetting.RetailSearchStreamLimit && info.IsStream && info.RelayFormat == types.RelayFormatOpenAIResponses && gjson.GetBytes(raw, "stream").Type == gjson.True {
			// 普通线路不接收站点补写的参数；响应处理器在转发每个事件前检查预算。
			c.Set("retail_search_stream_limit", searchLimit)
			setTool = false
		}
		serialLite := c.GetBool("retail_serial_client_tools")
		if serialLite && (!strings.HasSuffix(req.URL.Path, "/responses") || (info.ChannelType != constant.ChannelTypeOpenAI && info.ChannelType != constant.ChannelTypeCodex) || !retailClientOnlyCatalog(gjson.GetBytes(raw, "tools")) || gjson.GetBytes(raw, "parallel_tool_calls").Type != gjson.False) {
			return retailRejection(c, "dispatch", "serial_tool_route_changed", retailprice.ErrConfig)
		}
		if setOutput || setTool || serialLite {
			var body map[string]common.RawMessage
			if common.Unmarshal(raw, &body) != nil {
				return retailRejection(c, "dispatch", "override_json", retailprice.ErrConfig)
			}
			if serialLite {
				// 此线路无法执行 false。原生响应处理器只交付经验证的单次客户端调用。
				delete(body, "parallel_tool_calls")
			}
			if setTool {
				body["max_tool_calls"], err = common.Marshal(outgoingLimit)
				if err != nil {
					return err
				}
			}
			if setOutput {
				body[limitField], err = common.Marshal(quote.OutputLimit)
			}
			if err != nil {
				return err
			}
			raw, err = common.Marshal(body)
			if err != nil {
				return err
			}
			_ = req.Body.Close()
			req.Body = io.NopCloser(bytes.NewReader(raw))
			req.ContentLength = int64(len(raw))
			req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
		}
	}
	// Count the body after administrator overrides and protocol conversion as well;
	// the original request's estimate does not bound an injected system prompt.
	var finalRequest dto.Request
	switch {
	case quote.Model.Kind == "image" && ((strings.HasSuffix(req.URL.Path, "/images/edits") && c.Request.URL.Path == "/v1/images/edits") || (strings.HasSuffix(req.URL.Path, "/images/generations") && c.Request.URL.Path != "/v1/images/edits")):
		finalRequest = &dto.ImageRequest{}
	case strings.HasSuffix(req.URL.Path, "/responses") && quote.Model.Kind != "image":
		finalRequest = &dto.OpenAIResponsesRequest{}
	case strings.HasSuffix(req.URL.Path, "/messages") && quote.Model.Kind != "image":
		finalRequest = &dto.ClaudeRequest{}
	case strings.HasSuffix(req.URL.Path, "/chat/completions") && quote.Model.Kind != "image":
		finalRequest = &dto.GeneralOpenAIRequest{}
	default:
		return retailRejection(c, "dispatch", "dispatch_endpoint", retailprice.ErrConfig)
	}
	if common.Unmarshal(raw, finalRequest) != nil {
		return retailRejection(c, "dispatch", "dispatch_decode", retailprice.ErrConfig)
	}
	tokens, err := CountRequestToken(c, finalRequest.GetTokenCountMeta(), info)
	if denied := retailInputEstimateRejection(c, "dispatch", tokens, err, quote); denied != nil {
		return denied
	}
	// Persist the actual supplier tariff, never just the mutable channel identity.
	audit := map[string]any{"pricing_version": version, "product": quote.ProductID, "model": fresh.Model, "rates": book.Rates, "group_bindings": book.GroupBindings, "public_rate_sync": book.PublicRateSync}
	// 只记本次用到的两个分组及其报价时间，避免把所有上游的完整快照复制进每笔流水。
	if len(book.SiteFeeds) > 0 {
		tariffs := map[int]any{}
		groups := book.RegisteredGroups()
		for _, id := range []int{rateSourceID, info.ChannelId} {
			site := book.RateSiteByChannel[id]
			if site == 0 || groups[id] == "" {
				continue
			}
			rate, err := book.BoundRate(retailprice.GroupBinding{ChannelID: id, UpstreamGroup: groups[id]})
			if err != nil {
				return err
			}
			feed := book.SiteFeeds[site]
			tariffs[id] = map[string]any{"site_id": site, "rate": rate, "source": feed.URL, "updated_at": feed.Snapshot.UpdatedAt, "fetched_at": feed.Snapshot.FetchedAt}
		}
		audit["site_group_tariffs"] = tariffs
	}
	snapshot, err := common.Marshal(audit)
	if err != nil {
		return err
	}
	result := model.DB.Model(&model.RetailAttempt{}).Where("id = ? AND request_id = ?", c.GetInt("retail_attempt_id"), info.RequestId).Update("supply_snapshot", string(snapshot))
	if result.Error != nil {
		return result.Error
	}
	// A successful SQL statement can still match no attempt. Never procure without
	// the durable record needed to reconcile the exact price accepted for this call.
	if result.RowsAffected != 1 {
		return retailprice.ErrUsage
	}
	if reference != "" {
		return attachStudioReference(req, raw, reference, info.ChannelSetting.StudioImageEditJSON)
	}
	// 普通 API 的文件已规范化为内嵌图片。在最终计费校验后按渠道约定编码，只发送一次。
	if c.Request.URL.Path == "/v1/images/edits" && c.GetBool("retail_public_image") && !info.ChannelSetting.StudioImageEditJSON {
		return attachRetailEditForm(req, raw)
	}
	return nil
}

// retailReplayContents 按顺序提取客户端随 Responses input 数组携带的推理或压缩历史。
// 比较类型和内容，避免把外观相同但语义不同的输入项视为等价；只在本次请求内使用。
func retailReplayContents(raw []byte) []string {
	var contents []string
	input := gjson.GetBytes(raw, "input")
	if !input.IsArray() {
		return nil
	}
	input.ForEach(func(_, item gjson.Result) bool {
		if ciphertext, ok := retailReplayCiphertext(item); ok {
			contents = append(contents, item.Get("type").String(), ciphertext)
		}
		return true
	})
	return contents
}

// retailReplayCiphertext 识别 Responses 支持的自包含密文，不把普通消息或工具字段当成凭据。
func retailReplayCiphertext(item gjson.Result) (string, bool) {
	kind := item.Get("type").String()
	ciphertext := item.Get("encrypted_content")
	return ciphertext.Str, (kind == "reasoning" || kind == "compaction") && ciphertext.Type == gjson.String && ciphertext.Str != ""
}

// validateRetailRequest 校验入站和最终出站的实际协议，工作台上传图片的许可仅限本次请求。
func validateRetailRequest(c *gin.Context, raw []byte, kind, path string, claudeSearch bool) error {
	if kind != "image" {
		if strings.HasPrefix(path, "/v1beta/models/") {
			return validateRetailGeminiRequest(raw, extractRetailGeminiModel(path))
		}
		var vision map[string]int
		if HasStudioVision(c.Request) {
			vision = c.Request.Context().Value(studioVisionKey{}).(map[string]int)
		}
		return validateRetailChatWithOptions(raw, vision, strings.HasSuffix(path, "/responses"), c.GetString("retail_previous_response"), c.GetString("retail_responses_utility") == "compact", c.GetInt("retail_fast_channel") > 0, claudeSearch)
	}
	edit := c.Request.URL.Path == "/v1/images/edits"
	return validateRetailBody(raw, kind, edit, studioReferencePath(c.Request, edit) != "")
}

// validateRetailTextBody 按普通文本协议校验消息，不开放 Responses 专用的回放输入。
func validateRetailTextBody(raw []byte) error {
	return validateRetailChat(raw, nil, false, "")
}

// UniqueRetailKeys 在解析、改写或计量之前检查重复字段，确保各阶段看到同一份输入。
func UniqueRetailKeys(root gjson.Result) bool {
	// Reject duplicate keys at every depth: inspectors and upstream JSON parsers
	// may otherwise disagree about which model, quantity or content type wins.
	objects := []gjson.Result{root}
	for len(objects) > 0 {
		item := objects[len(objects)-1]
		objects = objects[:len(objects)-1]
		seen := map[string]bool{}
		duplicate := false
		item.ForEach(func(key, value gjson.Result) bool {
			if item.IsObject() {
				if seen[key.String()] {
					duplicate = true
					return false
				}
				seen[key.String()] = true
			}
			if value.IsObject() || value.IsArray() {
				objects = append(objects, value)
			}
			return true
		})
		if duplicate {
			return false
		}
	}
	return true
}

// validateRetailChat 校验文本计费契约。原生 Responses 只在 input 数组的直接元素中
// 接受加密历史和工具回放；工具结果仍须遵守本次请求的媒体许可。
func validateRetailChat(raw []byte, vision map[string]int, responses bool, previous string) error {
	return validateRetailChatWithOptions(raw, vision, responses, previous, false, false, false)
}

// validateRetailChatWithOptions 仅在服务端标记的新协议路径开放压缩触发和已验证的高速服务档位。
func validateRetailChatWithOptions(raw []byte, vision map[string]int, responses bool, previous string, compact, fastGroup, claudeSearch bool) error {
	root := gjson.ParseBytes(raw)
	if !gjson.ValidBytes(raw) || !root.IsObject() {
		return retailFieldError{"json_object", "body"}
	}
	if !UniqueRetailKeys(root) {
		return retailFieldError{"duplicate_json_key", "body"}
	}
	// 引用必须是中间件已经按本地用户和 Key 验证过的同一个回复 ID。
	if ref := root.Get("previous_response_id"); ref.Type != gjson.Null && (!responses || ref.Type != gjson.String || ref.Str != previous) {
		return retailFieldError{"previous_response_mismatch", "previous_response_id"}
	}
	for _, field := range []string{"audio", "modalities", "background", "conversation", "prompt", "service_tier", "speed", "parameters"} {
		v := root.Get(field)
		if !v.Exists() || v.Type == gjson.Null {
			continue
		}
		if field == "service_tier" && (v.String() == "default" || responses && retailServiceTierAllowed(v.Str, fastGroup)) {
			continue
		}
		if field == "background" && v.Type == gjson.False {
			continue
		}
		return retailFieldError{"unsupported_parameter", field}
	}
	if n := root.Get("n"); n.Exists() && (n.Type != gjson.Number || n.Float() != 1) {
		return retailFieldError{"candidate_count", "n"}
	}
	toolField := "tools"
	valid := true
	clientDiscovery := false
	root.Get("tools").ForEach(func(_, tool gjson.Result) bool {
		typ := tool.Get("type").String()
		if responses && typ == "namespace" {
			if field := retailClientToolField(tool); field != "" {
				valid = false
				toolField = retailItemField(raw, tool, field)
			}
		} else if responses && typ == "tool_search" {
			// 这里只出售模型文本；查询客户端的工具目录不触发托管联网搜索。
			valid = tool.Get("execution").Str == "client"
			clientDiscovery = valid
			if !valid {
				toolField = retailItemField(raw, tool, "execution")
			}
		} else if claudeSearch && typ == "web_search_20250305" {
			valid = tool.Get("name").Str == dto.BuildInToolWebSearch
		} else {
			valid = typ == "function" || (responses && (typ == "custom" || typ == dto.BuildInToolImageGeneration || typ == dto.BuildInToolWebSearch)) || (typ == "" && tool.Get("input_schema").Exists())
		}
		if !valid && toolField == "tools" {
			toolField = retailItemField(raw, tool, "type")
		}
		return valid
	})
	if !valid {
		return retailFieldError{"unsupported_tool", toolField}
	}
	remaining := maps.Clone(vision)
	queue := []gjson.Result{root.Get("messages"), root.Get("system")}
	input := root.Get("input")
	if compact {
		items := input.Array()
		if len(items) < 2 || items[len(items)-1].Get("type").Str != "compaction_trigger" || root.Get("stream").Type != gjson.True {
			return retailFieldError{"compact_envelope", "input"}
		}
	}
	if responses && input.IsArray() {
		items := input.Array()
		for index, item := range items {
			// 只有直接位于 Responses input 的条目才是工具历史；工具返回的媒体
			// 仍须走普通内容检查，不能因为外层调用已完成就放行。
			_, encrypted := retailReplayCiphertext(item)
			switch item.Get("type").Str {
			case "compaction_trigger":
				// 只允许独立压缩入口追加一个无参数触发项，渠道覆盖也必须保留末尾触发项。
				if !compact || index != len(items)-1 || len(item.Map()) != 1 {
					return retailFieldError{"compact_trigger", retailItemField(raw, item, "type")}
				}
				continue
			case "custom_tool_call":
				if item.Get("input").Type != gjson.String {
					return retailFieldError{"tool_call_input", retailItemField(raw, item, "input")}
				}
			case "custom_tool_call_output":
				output := item.Get("output")
				if output.Type != gjson.String && !output.IsArray() {
					return retailFieldError{"tool_call_output", retailItemField(raw, item, "output")}
				}
			case "tool_search_call", "tool_search_output":
				// 出站参数覆盖也会经过此处。仅放行本轮获准的客户端发现，并重新核对嵌套目录。
				if !clientDiscovery || item.Get("execution").Str != "client" {
					return retailFieldError{"unsupported_tool", retailItemField(raw, item, "execution")}
				}
				if _, err := retailClientSearchReplay(item); err != nil {
					var field retailFieldError
					if errors.As(err, &field) {
						field.field = retailItemField(raw, item, field.field)
						return field
					}
					return err
				}
			case "web_search_call":
				// 历史动作只作为模型上下文，不访问 URL，也不启用新搜索。
				if item.Get("status").Str != "completed" {
					return retailFieldError{"search_history_status", retailItemField(raw, item, "status")}
				}
				if _, err := dto.NormalizeResponsesWebSearchAction([]byte(item.Get("action").Raw)); err != nil {
					return retailFieldError{"search_history_action", retailItemField(raw, item, "action")}
				}
			default:
				if !encrypted {
					queue = append(queue, item)
					continue
				}
			}
			if item.Get("image_url").Exists() || item.Get("audio").Exists() || (!encrypted && item.Get("encrypted_content").Exists()) {
				return retailFieldError{"replay_unexpected_media", retailItemField(raw, item, "")}
			}
			queue = append(queue, item.Get("content"), item.Get("output"))
		}
	} else {
		queue = append(queue, input)
	}
	for len(queue) > 0 {
		item := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if item.IsArray() {
			queue = append(queue, item.Array()...)
			continue
		}
		if !item.IsObject() {
			continue
		}
		typ := item.Get("type").String()
		if typ == "image_url" || typ == "input_image" || typ == "image" {
			// Protocol conversion may change the wrapper, but cannot add URLs or substitute bytes.
			var uri string
			switch typ {
			case "image_url":
				uri = item.Get("image_url.url").String()
			case "input_image":
				uri = item.Get("image_url").String()
			case "image":
				if item.Get("source.type").String() == "base64" {
					uri = "data:" + item.Get("source.media_type").String() + ";base64," + item.Get("source.data").String()
				}
			}
			if remaining[uri] == 0 {
				return retailFieldError{"unregistered_image", retailItemField(raw, item, "")}
			}
			remaining[uri]--
			if remaining[uri] == 0 {
				delete(remaining, uri)
			}
			continue
		}
		if !slices.Contains([]string{"", "message", "text", "input_text", "output_text", "function_call", "function_call_output", "tool_use", "tool_result", "thinking", "reasoning"}, typ) {
			return retailFieldError{"unsupported_content_type", retailItemField(raw, item, "type")}
		}
		if item.Get("encrypted_content").Exists() || item.Get("image_url").Exists() || item.Get("audio").Exists() {
			return retailFieldError{"content_unexpected_media", retailItemField(raw, item, "")}
		}
		// Responses function results use output, while messages/tool results use
		// content. Both can contain media and therefore need the same text-only gate.
		queue = append(queue, item.Get("content"), item.Get("output"))
	}
	if len(remaining) > 0 {
		return retailFieldError{"unconsumed_image", "content"}
	}
	return nil
}

// validRetailGeminiTextUsage accepts metered text and reasoning with a matching total.
// Tool and non-text categories need a separate tariff and cannot be treated as ordinary input.
func validRetailGeminiTextUsage(raw *dto.GeminiUsageMetadata) bool {
	for _, count := range []int{raw.PromptTokenCount, raw.CandidatesTokenCount, raw.ThoughtsTokenCount} {
		if count < 0 || count > 2000000 {
			return false
		}
	}
	if raw.ToolUsePromptTokenCount != 0 || len(raw.ToolUsePromptTokensDetails) != 0 || raw.CachedContentTokenCount < 0 || raw.CachedContentTokenCount > raw.PromptTokenCount {
		return false
	}
	if raw.TotalTokenCount <= 0 || raw.TotalTokenCount != raw.PromptTokenCount+raw.CandidatesTokenCount+raw.ThoughtsTokenCount {
		return false
	}
	// Optional modality details can be partial, but cannot exceed their parent counter.
	for _, category := range []struct {
		parts     []dto.GeminiPromptTokensDetails
		remaining int
	}{{raw.PromptTokensDetails, raw.PromptTokenCount}, {raw.CandidatesTokensDetails, raw.CandidatesTokenCount}} {
		for _, part := range category.parts {
			if part.TokenCount < 0 || part.TokenCount > category.remaining || !strings.EqualFold(part.Modality, "TEXT") {
				return false
			}
			category.remaining -= part.TokenCount
		}
	}
	return true
}

// unmeteredRetailTextFailure identifies an ended text stream with missing or estimated token counts.
// Confirmed counters recorded by the gateway are billable without a separate receipt. A malformed supplier receipt still requires reconciliation.
func unmeteredRetailTextFailure(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) bool {
	quote := info.RetailQuote
	if !quote.ActualTextUsage || quote.Model.Kind != "text" || info.StreamStatus == nil {
		return false
	}
	outcome := info.StreamStatus.OutcomeSnapshot()
	// A missing terminal is evidence of interruption only once the transport has ended.
	switch outcome.Response {
	case relaycommon.ResponseOutcomeCompleted:
		return false
	case relaycommon.ResponseOutcomeUnknown:
		ended := outcome.EndReason != relaycommon.StreamEndReasonNone
		if !ended || info.StreamStatus.IsNormalEnd() && !outcome.HasErrors && !outcome.ExpectsTerminal {
			return false
		}
	}
	if usage != nil && usage.BillingUsage != nil {
		return usage.BillingUsage.Estimated
	}
	return usage == nil || common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens) || !dto.HasOpenAIUsageTokens(usage) && usage.OutputTokensDetails == nil && usage.Cost == nil
}

// SettleRetailTextPrice applies the frozen CNY schedule to request counters and confirmed tools.
// A reservation is an advance payment, never a token measurement.
func SettleRetailTextPrice(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, claude bool) (int, error) {
	if info.RetailQuote.Model.Kind == "image" {
		return settleRetailImagePrice(c, info, usage)
	}
	unmeteredFailure := unmeteredRetailTextFailure(c, info, usage)
	partialValue, _ := c.Get("retail_confirmed_partial_search")
	_, hasPartial := partialValue.(int)
	partial := hasPartial && info.RetailSearchByUsage && info.RetailSearchUnverified && info.RetailQuote.ActualTextUsage && info.RetailQuote.ImageToolLimit == 0
	if c.GetBool("retail_metering_unverified") && !(partial && unmeteredFailure) {
		return 0, retailprice.ErrUsage
	}
	if !unmeteredFailure && (usage == nil || common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens) || usage.BillingUsage != nil && usage.BillingUsage.Estimated) {
		return 0, retailprice.ErrUsage
	}
	// Validate raw aliases and the frozen provider snapshot before normalization:
	// positive-only fallback rules can otherwise hide malformed negative counters.
	imageFee, err := retailImageToolCharge(info)
	if err != nil {
		return 0, err
	}
	searchFee := decimal.Zero
	searchCount := 0
	if q := info.RetailQuote; q.SearchLimit > 0 {
		// 声明工具只预留余额；有真实调用才收费。上游用量异常时保留预授权交给原有复核流程。
		if info.ResponsesUsageInfo == nil || info.BuiltInTools[dto.BuildInToolWebSearch] == nil {
			return 0, retailprice.ErrUsage
		}
		searchCount = info.BuiltInTools[dto.BuildInToolWebSearch].CallCount
		if partial {
			searchCount = c.GetInt("retail_confirmed_partial_search")
		}
		price, err := retailprice.Amount(q.SearchUnitCNY)
		if err != nil || !price.IsPositive() || info.RetailSearchUnverified && !partial || searchCount < 0 || searchCount > relaycommon.MaxBillableToolCallCount || !info.RetailSearchByUsage && searchCount > q.SearchLimit {
			return 0, retailprice.ErrUsage
		}
		searchFee = price.Mul(decimal.NewFromInt(int64(searchCount)))
	}
	if unmeteredFailure {
		// Estimated token counts have no customer price. Independently confirmed tool calls still cost money.
		usage = &dto.Usage{}
	}
	sources := []*dto.Usage{usage}
	if snapshot := usage.BillingUsage; snapshot != nil {
		if raw := snapshot.GeminiUsageMetadata; raw != nil && (!info.RetailQuote.ActualTextUsage || !validRetailGeminiTextUsage(raw) || snapshot.Source != dto.BillingUsageSourceGeminiChat || snapshot.OpenAIUsage != nil || snapshot.ClaudeUsage != nil) {
			return 0, retailprice.ErrUsage
		}
		if snapshot.OpenAIUsage != nil {
			sources = append(sources, snapshot.OpenAIUsage)
		}
		if raw := snapshot.ClaudeUsage; raw != nil {
			for _, count := range []int{raw.InputTokens, raw.OutputTokens, raw.CacheReadInputTokens, raw.CacheCreationInputTokens, raw.ClaudeCacheCreation5mTokens, raw.ClaudeCacheCreation1hTokens, raw.GetCacheCreation5mTokens(), raw.GetCacheCreation1hTokens()} {
				if count < 0 || count > 2000000 {
					return 0, retailprice.ErrUsage
				}
			}
			if tools := raw.ServerToolUse; tools != nil {
				// 已报价的搜索只按实际次数收一次；其他服务端工具仍然没有报价。
				if tools.WebFetchRequests != 0 || tools.CodeExecutionRequests != 0 || tools.ToolSearchRequests != 0 || tools.WebSearchRequests < 0 || tools.WebSearchRequests > info.RetailQuote.SearchLimit {
					return 0, retailprice.ErrUsage
				}
				if info.RetailQuote.SearchLimit > 0 && tools.WebSearchRequests != info.BuiltInTools[dto.BuildInToolWebSearch].CallCount {
					return 0, retailprice.ErrUsage
				}
			}
		}
	}
	if info.RetailQuote.ActualTextUsage && usage.BillingUsage != nil {
		// A supplied but unreadable snapshot cannot authorize a debit from display counters.
		canonical, ok := usageFromBillingUsage(usage)
		if !ok {
			return 0, retailprice.ErrUsage
		}
		usage = canonical
		claude = usage.UsageSemantic == dto.BillingUsageSemanticAnthropic
		if claude && usage.PromptTokensDetails.CachedCreationTokens != usage.ClaudeCacheCreation5mTokens+usage.ClaudeCacheCreation1hTokens {
			// Different cache lifetimes have separate prices. An ambiguous split needs reconciliation.
			return 0, retailprice.ErrUsage
		}
	} else if info.RetailQuote.ActualTextUsage && !claude && usage.UsageSemantic != dto.BillingUsageSemanticAnthropic {
		// Some adapters store counters directly. Cache hits are part of total input
		// on these protocols and must be removed from full-price input exactly once.
		if usage.InputTokens > 0 && usage.PromptTokens > 0 && usage.InputTokens != usage.PromptTokens || usage.OutputTokens > 0 && usage.CompletionTokens > 0 && usage.OutputTokens != usage.CompletionTokens {
			return 0, retailprice.ErrUsage
		}
		usage = dto.NormalizeOpenAIUsageCounters(usage)
	} else {
		usage = effectiveBillingUsage(usage)
	}
	sources = append(sources, usage)
	for _, source := range sources {
		if source == nil {
			return 0, retailprice.ErrUsage
		}
		for _, count := range []int{source.PromptTokens, source.CompletionTokens, source.InputTokens, source.OutputTokens, source.PromptCacheHitTokens, source.ClaudeCacheCreation5mTokens, source.ClaudeCacheCreation1hTokens} {
			if count < 0 || count > 2000000 {
				return 0, retailprice.ErrUsage
			}
		}
		for _, input := range []*dto.InputTokenDetails{&source.PromptTokensDetails, source.InputTokensDetails} {
			if input == nil {
				continue
			}
			// Vision tokens are included in provider input totals. A breakdown must fit that
			// total and is billable only for requests whose attachment set we verified.
			if input.AudioTokens != 0 || input.ImageTokens < 0 || input.ImageTokens > max(source.PromptTokens, source.InputTokens) || (input.ImageTokens > 0 && !HasStudioVision(c.Request)) {
				return 0, retailprice.ErrUsage
			}
			for _, count := range []int{input.CachedTokens, input.CacheWriteTokens, input.CachedCreationTokens} {
				if count < 0 || count > 2000000 {
					return 0, retailprice.ErrUsage
				}
			}
		}
		for _, output := range []*dto.OutputTokenDetails{&source.CompletionTokenDetails, source.OutputTokensDetails} {
			if output == nil {
				continue
			}
			// 上游若把生成图片 token 算进总输出，只有已交付且按张报价的图片可以扣除这部分。
			if output.AudioTokens != 0 || output.ImageTokens < 0 || output.ImageTokens > max(source.CompletionTokens, source.OutputTokens) || (output.ImageTokens > 0 && !imageFee.IsPositive()) {
				return 0, retailprice.ErrUsage
			}
		}
	}
	// 按张收取的图片不再按文本输出 token 重复计费。
	params := BuildTieredTokenParams(usage, claude, map[string]bool{"cr": true, "cc": true, "cc1h": true, "img_o": imageFee.IsPositive()})
	if !unmeteredFailure && info.RetailQuote.ActualTextUsage && params.Len == 0 && params.C == 0 && !imageFee.IsPositive() && !searchFee.IsPositive() {
		// An empty provider counter is not evidence that a completed call was free.
		return 0, retailprice.ErrUsage
	}
	values := []float64{params.P, params.C, params.CR, params.CC, params.CC1h, params.Len}
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 2000000 || math.Trunc(v) != v {
			return 0, retailprice.ErrUsage
		}
	}
	settlementQuote := info.RetailQuote
	if !settlementQuote.ActualTextUsage && claude && searchCount > 0 && params.C > float64(settlementQuote.OutputLimit) {
		// Anthropic 的 usage.output_tokens 会把搜索工具执行内容一起计入，
		// 而客户端 max_output_tokens 约束的是可见文本。只在实际调用搜索后
		// 放宽到模型总上限，既按上游实际成本收费，又不放开普通请求的输出边界。
		if settlementQuote.Model.MaxOutput <= 0 || params.C > float64(settlementQuote.Model.MaxOutput) {
			return 0, retailprice.ErrUsage
		}
		relaxed := *settlementQuote
		relaxed.OutputLimit = int(params.C)
		settlementQuote = &relaxed
	}
	counts := [5]int{int(params.P), int(params.C), int(params.CR), int(params.CC), int(params.CC1h)}
	amount, err := settlementQuote.Charge(int(params.Len), counts)
	if err != nil {
		return 0, err
	}
	quota, charged, err := model.RetailCNYQuota(amount.Add(imageFee).Add(searchFee), info.RetailQuote.WalletCNYPerUnit)
	if err != nil {
		return 0, err
	}
	reserve, _ := decimal.NewFromString(info.RetailQuote.ReservedCNY)
	// Actual-usage orders apply the same metering rules above and below the hold.
	// Older fixed-budget orders retain their original monetary limit.
	if !info.RetailQuote.ActualTextUsage && !info.RetailQuote.EstimatedTextHold && charged.GreaterThan(reserve) {
		return 0, retailprice.ErrBudget
	}
	if unmeteredFailure {
		c.Set("retail_unmetered_failure", true)
	}
	// 记录结算函数实际采用的互斥用量；展示计数可能包含缓存或生图输出，不能据此还原收费。
	receipt := map[string]any{
		"context": int(params.Len), "input": int(params.P), "output": int(params.C), "cache_read": int(params.CR),
		"cache_write": int(params.CC), "cache_write_1h": int(params.CC1h), "token_cny": amount.String(),
		"before_rounding_cny": amount.Add(imageFee).Add(searchFee).String(),
	}
	// 售价已在报价时包含分组倍率。收据只记录本单采用的值，不用采购倍率或当前配置补历史。
	if settlementQuote.SaleFactor.IsPositive() {
		receipt["sale_factor"] = settlementQuote.SaleFactorText()
	}
	if searchFee.IsPositive() {
		search := map[string]any{"count": searchCount, "unit": settlementQuote.SearchUnitCNY, "amount": searchFee.String()}
		// 销售倍率包含本单的定价规则；采购倍率或当前分组配置不能替代它。
		if settlementQuote.SearchBaseCNY != "" && settlementQuote.SearchSaleFactor != "" {
			search["base_unit"], search["sale_factor"] = settlementQuote.SearchBaseCNY, settlementQuote.SearchSaleFactor
		}
		receipt["search"] = search
	}
	if imageFee.IsPositive() {
		receipt["image"] = map[string]any{"count": info.BuiltInTools[dto.BuildInToolImageGeneration].CallCount, "unit": settlementQuote.ImageToolUnitCNY, "amount": imageFee.String()}
	}
	imageCount := 0
	if imageFee.IsPositive() {
		imageCount = info.BuiltInTools[dto.BuildInToolImageGeneration].CallCount
	}
	if original, ok := originalRetailTextCost(*settlementQuote, int(params.Len), counts, searchCount, imageCount); ok {
		receipt["original_cny"] = original.String()
	}
	c.Set("retail_charge_breakdown", receipt)
	c.Set("retail_actual_cny", charged.String())
	return quota, nil
}

// originalRetailTextCost 用报价中冻结的原始阶梯与工具原价计算同一份用量在倍率为 1 时的费用。
// 使用报价副本复用阶梯和舍入规则；旧报价缺少任一已用项目的原价时不写此字段，不影响钱包结算。
func originalRetailTextCost(quote retailprice.Quote, context int, counts [5]int, searches, images int) (decimal.Decimal, bool) {
	quote.Sale = quote.Model.Tiers
	total, err := quote.Charge(context, counts)
	if err != nil {
		return decimal.Zero, false
	}
	for _, item := range []struct {
		count int
		unit  string
	}{{searches, quote.SearchBaseCNY}, {images, quote.ImageToolBaseCNY}} {
		if item.count == 0 {
			continue
		} // 未调用的工具无需记录原价。
		price, err := decimal.NewFromString(item.unit)
		if err != nil || !price.IsPositive() {
			return decimal.Zero, false
		}
		total = total.Add(price.Mul(decimal.NewFromInt(int64(item.count))))
	}
	return total, true
}

// retailToolLimit 确定指定内置工具可采购的最大次数，仅原生 Responses 使用上游内置工具。
// 未指定次数按一次预留；原生 Responses 搜索按实结算，显式上限和生图仍按上限约束。
func retailToolLimit(raw []byte, path, kind string) (int, error) {
	tools := gjson.GetBytes(raw, "tools")
	found := false
	cap := gjson.GetBytes(raw, "max_tool_calls")
	for _, tool := range tools.Array() {
		if kind == dto.BuildInToolWebSearch && strings.HasSuffix(path, "/messages") && tool.Get("type").Str == "web_search_20250305" {
			// Messages 没有全局工具上限，必须在唯一的搜索工具上核对实际发给供应商的 max_uses。
			if found || cap.Exists() || tool.Get("name").Str != kind || !tool.Get("max_uses").Exists() {
				return 0, retailFieldError{"tool_declaration", "tools"}
			}
			found, cap = true, tool.Get("max_uses")
			continue
		}
		if tool.Get("type").Str != kind {
			continue
		}
		if found || !strings.HasSuffix(path, "/responses") {
			return 0, retailFieldError{"tool_declaration", "tools"}
		}
		found = true
	}
	if !found {
		return 0, nil
	}
	if !cap.Exists() {
		return 1, nil
	}
	if cap.Type != gjson.Number || cap.Float() != math.Trunc(cap.Float()) || cap.Float() < 1 || cap.Float() > dto.MaxImageN {
		return 0, retailFieldError{"tool_limit", "max_tool_calls"}
	}
	return int(cap.Int()), nil
}

// freezeRetailTool 在钱包预留前冻结工具的人民币单价；站内工具价以每千次为单位。
// 搜索与图片都按本站销售倍率冻结单价。结算沿用已冻结单价。
func freezeRetailTool(q *retailprice.Quote, tool string, perThousand float64, limit int) error {
	if limit < 1 || limit > dto.MaxImageN || perThousand <= 0 || math.IsNaN(perThousand) || math.IsInf(perThousand, 0) {
		return retailprice.ErrConfig
	}
	searchBase := decimal.New(1, -2)
	base := decimal.NewFromFloat(perThousand).Shift(-3)
	unit := base.Mul(q.SaleFactor).RoundCeil(8)
	if tool == dto.BuildInToolWebSearch {
		// 搜索的基础费率是每次 0.01；新订单和其他模型一样只乘一次本站销售倍率。
		unit = searchBase.Mul(q.SaleFactor).RoundCeil(8)
	}
	if !unit.IsPositive() {
		return retailprice.ErrConfig
	}
	if _, err := retailprice.Amount(unit.String()); err != nil {
		return err
	}
	held, err := retailprice.Amount(q.ReservedCNY)
	if err != nil {
		return err
	}
	switch tool {
	case dto.BuildInToolImageGeneration:
		q.ImageToolUnitCNY, q.ImageToolLimit, q.ImageToolBaseCNY = unit.String(), limit, base.String()
	case dto.BuildInToolWebSearch:
		q.SearchUnitCNY, q.SearchLimit = unit.String(), limit
		q.SearchBaseCNY, q.SearchSaleFactor = searchBase.String(), q.SaleFactorText()
	default:
		return retailprice.ErrConfig
	}
	q.ReservedCNY = held.Add(unit.Mul(decimal.NewFromInt(int64(limit)))).String()
	return nil
}

// retailImageToolCharge 使用流式与非流式适配器去重后的完成数。上游超出授权上限时进入用量复核。
func retailImageToolCharge(info *relaycommon.RelayInfo) (decimal.Decimal, error) {
	quote := info.RetailQuote
	if info.ResponsesUsageInfo == nil || info.BuiltInTools[dto.BuildInToolImageGeneration] == nil {
		if quote.ImageToolLimit > 0 {
			return decimal.Zero, retailprice.ErrUsage
		}
		return decimal.Zero, nil
	}
	count := info.BuiltInTools[dto.BuildInToolImageGeneration].CallCount
	if count < 0 || count > quote.ImageToolLimit {
		return decimal.Zero, retailprice.ErrUsage
	}
	if count == 0 {
		return decimal.Zero, nil
	}
	unit, err := retailprice.Amount(quote.ImageToolUnitCNY)
	if err != nil || !unit.IsPositive() {
		return decimal.Zero, retailprice.ErrUsage
	}
	return unit.Mul(decimal.NewFromInt(int64(count))), nil
}
