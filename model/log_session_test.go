package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUsageLogPreviewAndStats 验证分页、免计数预览和统计都排除软删除记录，且个人预览始终按账号隔离。
func TestUsageLogPreviewAndStats(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			require.NoError(t, db.AutoMigrate(&Log{}))
			now := time.Now().Unix()
			rows := []Log{
				{UserId: 1, Content: "older", Quota: 3, CreatedAt: now - 120},
				{UserId: 1, Content: "latest", Quota: 5, CreatedAt: now},
				{UserId: 2, Content: "other", Quota: 7, CreatedAt: now},
				{UserId: 1, Content: "deleted", Quota: 11, CreatedAt: now},
			}
			for index := range rows {
				rows[index].Type = LogTypeConsume
				require.NoError(t, db.Create(&rows[index]).Error)
			}
			require.NoError(t, db.Delete(&rows[3]).Error)
			filter := LogFilter{StartTimestamp: now - 300, EndTimestamp: now}
			page, total, err := GetAllLogs(filter, 0, 2)
			require.NoError(t, err)
			require.Len(t, page, 2)
			assert.EqualValues(t, 3, total)
			assert.Equal(t, "other", page[0].Content)
			page, total, err = GetUserLogs(1, filter, 0, 1)
			require.NoError(t, err)
			require.Len(t, page, 1)
			assert.EqualValues(t, 2, total)
			filter.SkipTotal = true
			preview, total, err := GetUserLogs(1, filter, 0, 1)
			require.NoError(t, err)
			require.Len(t, preview, 1)
			assert.Equal(t, "latest", preview[0].Content)
			assert.EqualValues(t, -1, total)
			stat, err := SumUsedQuota(0, filter.StartTimestamp, now, "", "", "", 0, "", "", nil)
			require.NoError(t, err)
			assert.Equal(t, 15, stat.Quota)
			assert.Equal(t, 2, stat.Rpm)
		})
	}
}

// TestUserSessionUsage 验证完整标识的精确匹配，个人列表、导出和统计均不得串账号。
func TestUserSessionUsage(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	require.NoError(t, db.AutoMigrate(&Log{}))
	now := time.Now().Unix()
	for _, row := range []Log{
		{UserId: 1, SessionId: "abc", Type: LogTypeConsume, Quota: 7},
		{UserId: 1, SessionId: "abc", Type: LogTypeError},
		{UserId: 2, SessionId: "abc", Type: LogTypeConsume, Quota: 91},
		{UserId: 1, SessionId: "ABC", Type: LogTypeConsume, Quota: 51},
		{UserId: 1, Type: LogTypeConsume, Quota: 99},
	} {
		row.CreatedAt = now
		require.NoError(t, createLog(&row))
	}
	owner := 1
	filter := LogFilter{SessionId: "abc"}
	rows, count, err := GetUserLogs(owner, filter, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	require.Len(t, rows, 2)
	var types []int
	require.NoError(t, StreamUserLogs(t.Context(), owner, filter, func(row *Log) error {
		require.Equal(t, owner, row.UserId)
		require.Equal(t, "abc", row.SessionId)
		types = append(types, row.Type)
		return nil
	}))
	require.ElementsMatch(t, []int{LogTypeConsume, LogTypeError}, types)
	stat, err := SumUsedQuota(0, 0, 0, "", "", "", 0, "", filter.SessionId, &owner)
	require.NoError(t, err)
	require.Equal(t, 7, stat.Quota)
	require.Equal(t, 1, stat.Rpm)
}
