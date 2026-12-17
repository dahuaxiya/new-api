package service

import (
	_ "embed"
	"net/url"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// scripts/retail-chat-vision.py 从模型目录生成有序快照。每次发布固定一份，
// 避免入站和出站之间的外部目录更新改变同一请求的判定。
//
//go:embed retail_chat_vision.txt
var retailChatVisionCatalog string

var retailChatVisionModels = strings.Fields(retailChatVisionCatalog)

// RetailChatImageCatalog returns a copy so admin reads cannot disturb the sorted relay lookup.
func RetailChatImageCatalog() []string {
	return slices.Clone(retailChatVisionModels)
}

// retailChatImagePath 只允许出站保护能够逐张核对图片的协议。目录预判与最终请求共用此边界。
func retailChatImagePath(path string) bool {
	return strings.HasSuffix(path, "/chat/completions") || strings.HasSuffix(path, "/responses") || strings.HasSuffix(path, "/messages")
}

// RetailChatImageProtocol 检查零售准入后的自定义出站路径。只解析配置，不访问上游，实际请求仍由出站保护兜底。
func RetailChatImageProtocol(ch model.Channel, requested, mapped string) bool {
	var target string
	switch {
	case ch.Type == constant.ChannelTypeCustom:
		// 普通自定义渠道的 base URL 就是完整请求地址，不会自动补 /chat/completions。
		target = ch.GetBaseURL()
	case constant.IsAdvancedCustomChannel(ch.Type):
		config := common.GetAdvancedCustomPreset(ch.Type)
		if config == nil {
			var settings dto.ChannelOtherSettings
			// 不使用会修复并回写脏数据的 GetOtherSettings。无法解析时不承诺支持。
			if common.UnmarshalJsonStr(ch.OtherSettings, &settings) != nil {
				return false
			}
			config = settings.AdvancedCustom
		}
		if config == nil || config.Validate() != nil {
			return false
		}
		route, ok := config.MatchPathForModel("/v1/chat/completions", requested)
		if !ok {
			return false
		}
		target = strings.TrimSpace(route.UpstreamPath)
		if strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "//") {
			target = strings.TrimRight(ch.GetBaseURL(), "/") + target
		}
	default:
		// 其他已准入的标准适配器自行生成协议路径；渠道未加载时不能继承它们的能力。
		return ch.Type != 0
	}
	u, err := url.Parse(strings.ReplaceAll(target, "{model}", mapped))
	return err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") && retailChatImagePath(u.Path)
}

// RetailChatImageDecision reports the rule used by the relay for one exact upstream model.
// Source describes the winning rule, not a claim about the provider's underlying capability.
func RetailChatImageDecision(mapped string, mode model.ChatImageMode, channelModels []string) (allowed bool, source string) {
	if mapped == "" {
		// 缺少报价映射时无法绑定实际模型，即使旧配置误存了空值也必须拒绝。
		return false, "unmapped"
	}
	switch mode {
	case model.ChatImageEnabled:
		return true, "manual"
	case model.ChatImageDisabled:
		return false, "manual"
	}
	_, supported := slices.BinarySearch(retailChatVisionModels, mapped)
	if supported {
		return true, "catalog"
	}
	// 旧渠道登记只补充目录未收录的型号，不能绕过管理员禁用。
	if slices.Contains(channelModels, mapped) {
		return true, "channel"
	}
	return false, "unlisted"
}

// RetailChatAcceptsImages uses the same decision as the administrator's route details.
func RetailChatAcceptsImages(mapped string, mode model.ChatImageMode, channelModels []string) bool {
	allowed, _ := RetailChatImageDecision(mapped, mode, channelModels)
	return allowed
}

// allowRetailChatImages resolves the current override for a single routed request, failing closed on read errors.
func allowRetailChatImages(mapped string, channelModels []string) (bool, error) {
	if mapped == "" {
		return false, nil
	}
	modes, err := model.ModelChatImageModes([]string{mapped})
	if err != nil {
		return false, err
	}
	return RetailChatAcceptsImages(mapped, modes[mapped], channelModels), nil
}
