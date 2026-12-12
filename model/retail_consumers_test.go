package model

import (
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/stretchr/testify/require"
	"testing"
)

// TestRetailConsumersByRoute 验证同一商品多种引用只出现一次，其他渠道的孤立绑定仍可追踪。
func TestRetailConsumersByRoute(t *testing.T) {
	book := retailprice.Book{Products: []retailprice.Product{
		{ID: "crab", Name: "Gemini-螃蟹", BindingGroup: "gemini-ultra", RateSourceChannelID: 11, Routes: []retailprice.Route{{ChannelID: 11}}},
		{ID: "old", Name: "Gemini-Ultra", BindingGroup: "gemini ultra", Withdrawn: true, RateSourceChannelID: 7},
	}, GroupBindings: []retailprice.GroupBinding{
		{ChannelID: 11, LocalGroup: "gemini-ultra"}, {ChannelID: 7, LocalGroup: "gemini ultra"}, {ChannelID: 18, LocalGroup: "gemini-ultra"},
	}}
	require.Equal(t, map[int][]string{11: {"Gemini-螃蟹"}, 7: {"Gemini-Ultra"}, 18: {"gemini-ultra"}}, retailConsumers(book))
}
