package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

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
