package model

import (
	"time"

	"gorm.io/gorm"
)

// archiveUniqueRows releases a natural key while preserving every historical value. The row ID makes each archived index entry distinct even for concurrent or repeated enrollments.
func archiveUniqueRows(db *gorm.DB, row any) *gorm.DB {
	return db.Model(row).UpdateColumns(map[string]any{"archive_slot": gorm.Expr("id"), "deleted_at": time.Now().UTC()})
}

// migrateArchiveIndexes removes released indexes only after AutoMigrate has installed the constraints on active rows. A partially completed upgrade may safely run again.
func migrateArchiveIndexes(db *gorm.DB) error {
	m := db.Migrator()
	for _, entry := range []struct {
		row      any
		old, new string
	}{
		{&PasskeyCredential{}, "idx_passkey_credentials_user_id", "uq_active_passkey_owner"},
		{&PasskeyCredential{}, "idx_passkey_credentials_credential_id", "uq_active_passkey_cred"},
		{&ExternalIdentityClaim{}, "idx_external_identity_user", "uq_active_identity_owner"},
		{&ExternalIdentityClaim{}, "idx_external_identity_subject", "uq_active_identity_subject"},
		{&UserOAuthBinding{}, "ux_user_provider", "uq_active_oauth_owner"},
		{&UserOAuthBinding{}, "ux_provider_userid", "uq_active_oauth_subject"},
		{&CustomOAuthProvider{}, "idx_custom_oauth_providers_slug", "uq_active_provider_slug"},
		{&TaskPlugin{}, "uk_task_plugin_key_version", "uq_active_plugin_version"},
		{&SubscriptionPreConsumeRecord{}, "idx_subscription_pre_consume_records_request_id", "uq_active_preconsume_request"},
	} {
		if m.HasIndex(entry.row, entry.old) {
			if !m.HasIndex(entry.row, entry.new) {
				return gorm.ErrInvalidDB
			}
			if err := m.DropIndex(entry.row, entry.old); err != nil {
				return err
			}
		}
	}
	return nil
}
