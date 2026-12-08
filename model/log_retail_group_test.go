package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestRetailLogProductGroup separates two receipts billed under the same account
// group, including personal totals and export after the key's group has changed.
func TestRetailLogProductGroup(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	t.Setenv("SITE_MODE", "retail")
	require.NoError(t, db.AutoMigrate(&Log{}, &RetailPriceState{}))
	require.NoError(t, db.Create(&RetailPriceState{ID: 1, Payload: `{"products":[{"id":"p1","name":"gpt-50x"},{"id":"p2","name":"glm"}]}`}).Error)
	for _, row := range []Log{
		{UserId: 1, Quota: 7, Other: `{"retail_product":"p1"}`},
		{UserId: 1, Quota: 21, Other: `{"retail_product":"p2"}`},
		{UserId: 2, Quota: 99, Other: `{"retail_product":"p1"}`},
		{UserId: 1, Quota: 12},
	} {
		row.Type, row.Group, row.TokenId, row.CreatedAt = LogTypeConsume, "retail", 1, time.Now().Unix()
		require.NoError(t, createLog(&row))
	}
	filter := LogFilter{Group: "gpt-50x"}
	all, count, err := GetAllLogs(filter, 0, 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	require.Equal(t, "gpt-50x", all[0].Group)
	owner := 1
	stat, err := SumUsedQuota(0, 0, 0, "", "", "", 0, filter.Group, "", &owner)
	require.NoError(t, err)
	require.Equal(t, 7, stat.Quota)
	var exported []string
	require.NoError(t, StreamUserLogs(t.Context(), owner, filter, func(row *Log) error {
		exported = append(exported, row.Group)
		return nil
	}))
	require.Equal(t, []string{"gpt-50x"}, exported)
	rows, _, err := GetUserLogs(owner, LogFilter{}, 0, 10)
	require.NoError(t, err)
	var labels []string
	for _, row := range rows {
		labels = append(labels, row.Group)
	}
	require.ElementsMatch(t, []string{"", "glm", "gpt-50x"}, labels)
}
