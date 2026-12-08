package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// logProductNames maps the ID frozen on a receipt to the public group name.
// A nil map means hosting site: its existing account group remains authoritative.
type logProductNames map[string]string

// readLogProductNames reads only public labels once per query. Historical usage
// does not depend on current prices, availability, or the token's current policy.
func readLogProductNames(ctx context.Context) (logProductNames, error) {
	if !common.IsRetailSite() {
		return nil, nil
	}
	var state RetailPriceState
	result := DB.WithContext(ctx).Select("payload").Where("id = ?", 1).Limit(1).Find(&state)
	names := make(logProductNames)
	if result.Error != nil || result.RowsAffected == 0 {
		return names, result.Error
	}
	var catalog struct {
		Products []struct{ ID, Name string } `json:"products"`
	}
	if err := common.UnmarshalJsonStr(state.Payload, &catalog); err != nil {
		return nil, err
	}
	for _, p := range catalog.Products {
		names[p.ID] = p.Name
	}
	return names, nil
}

// display rewrites only the outgoing row. Without a recorded product the
// retail account group cannot establish which product was used.
func (names logProductNames) display(row *Log) {
	if names == nil {
		return
	}
	var receipt struct {
		Product string `json:"retail_product"`
	}
	row.Group = ""
	if common.UnmarshalJsonStr(row.Other, &receipt) == nil && receipt.Product != "" {
		row.Group = names[receipt.Product]
	}
}

// filter uses the same receipt identity for pagination, exports and totals.
// An unknown public name matches nothing rather than widening the query.
func (names logProductNames) filter(tx *gorm.DB, name string) *gorm.DB {
	if names == nil {
		return tx.Where("logs."+logGroupCol+" = ?", name)
	}
	var ids []string
	for id, label := range names {
		if label == name {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return tx.Where("1 = 0")
	}
	// Other is text; older rows without a receipt should remain non-matches.
	var expr string
	switch tx.Dialector.Name() {
	case "clickhouse":
		expr = "JSONExtractString(logs.other, 'retail_product')"
	case "postgres":
		expr = "(NULLIF(logs.other, '')::json ->> 'retail_product')"
	case "mysql":
		expr = "CASE WHEN JSON_VALID(logs.other) THEN JSON_UNQUOTE(JSON_EXTRACT(logs.other, '$.retail_product')) END"
	default:
		expr = "CASE WHEN json_valid(logs.other) THEN json_extract(logs.other, '$.retail_product') END"
	}
	return tx.Where(expr+" IN ?", ids)
}
