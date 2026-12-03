package model

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
)

// PageAccountNames reads only identity labels for owners already present on an authorized page.
// Logs may live in a separate database; a single main-database lookup avoids cross-database joins and per-row queries.
// @param ids Internal account keys already visible in the authorized response page.
// @return Names indexed by account key; missing accounts are omitted and callers should show the no-nickname fallback.
func PageAccountNames(ids []int) (map[int]struct{ Username, DisplayName string }, error) {
	names := make(map[int]struct{ Username, DisplayName string })
	if len(ids) == 0 {
		return names, nil
	}
	var rows []struct {
		Id                    int
		Username, DisplayName string
	}
	if err := DB.Unscoped().Model(&User{}).Select("id,username,display_name").Where("id IN ?", ids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		names[r.Id] = struct{ Username, DisplayName string }{r.Username, r.DisplayName}
	}
	return names, nil
}

// AuditTargetUserID extracts a quota or administration target without converting the audit record's other fields.
// @param entry An audit event read from the authorized audit page.
// @return The recorded target account key, or zero when the event has no valid target.
func AuditTargetUserID(entry *AuditLog) int {
	if entry == nil || entry.Other.Op == nil {
		return 0
	}
	raw, ok := entry.Other.Op.Params["target_user_id"].(json.RawMessage)
	if !ok {
		return 0
	}
	var id int
	if err := common.Unmarshal(raw, &id); err != nil || id < 1 {
		return 0
	}
	return id
}

// LogAdminActorID extracts an operator's internal key without re-encoding the surrounding log metadata.
// @param entry A log row returned by an already authorized page query.
// @return The operator key if admin_info is valid, or zero when the log has no recorded operator.
func LogAdminActorID(entry *Log) int {
	if entry == nil || entry.Other == "" {
		return 0
	}
	var metadata struct {
		AdminInfo struct {
			AdminID int `json:"admin_id"`
		} `json:"admin_info"`
	}
	if common.Unmarshal([]byte(entry.Other), &metadata) != nil {
		return 0
	}
	return metadata.AdminInfo.AdminID
}
