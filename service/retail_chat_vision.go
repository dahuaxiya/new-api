package service

import (
	_ "embed"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/model"
)

// scripts/retail-chat-vision.py 从模型目录生成有序快照。每次发布固定一份，
// 避免入站和出站之间的外部目录更新改变同一请求的判定。
//
//go:embed retail_chat_vision.txt
var retailChatVisionCatalog string

var retailChatVisionModels = strings.Fields(retailChatVisionCatalog)

// RetailChatAcceptsImages applies an administrator's exact-model override before consulting defaults.
// The legacy channel list remains a supplement in automatic mode.
func RetailChatAcceptsImages(mapped string, mode model.ChatImageMode, channelModels []string) bool {
	if mapped == "" {
		// 缺少报价映射时无法绑定实际模型，即使旧配置误存了空值也必须拒绝。
		return false
	}
	switch mode {
	case model.ChatImageEnabled:
		return true
	case model.ChatImageDisabled:
		return false
	}
	_, supported := slices.BinarySearch(retailChatVisionModels, mapped)
	return supported || slices.Contains(channelModels, mapped)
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
