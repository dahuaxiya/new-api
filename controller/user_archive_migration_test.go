package controller

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// releasedPAT preserves the deployed 7975b893d schema so that upgrades exercise existing rows and constraints.
type releasedPAT struct {
	Id         int    `json:"id"`
	UserId     int    `json:"-" gorm:"index"`
	Name       string `json:"name" gorm:"type:varchar(64)"`
	TokenHash  string `json:"token_ref" gorm:"type:varchar(64);uniqueIndex"`
	TokenHint  string `json:"token_hint" gorm:"type:varchar(8)"`
	Scopes     string `json:"-" gorm:"type:varchar(2048)"`
	ExpiresAt  int64  `json:"expires_at" gorm:"type:bigint;index"`
	LastUsedAt int64  `json:"last_used_at" gorm:"type:bigint"`
	LastUsedIp string `json:"last_used_ip" gorm:"type:varchar(64)"`
	CreatedAt  int64  `json:"created_at" gorm:"type:bigint"`
}

// TableName points the historical model at the same physical table as its successor.
func (releasedPAT) TableName() string { return "user_access_tokens" }

// TestAccountArchiveUpgrade checks fresh startup and upgrades, including repeat migration after revocation.
func TestAccountArchiveUpgrade(t *testing.T) {
	dialect := os.Getenv("TEST_SECURITY_DIALECT")
	if dialect == "" {
		dialect = "sqlite"
	}
	for _, kind := range []string{"fresh", "upgrade"} {
		t.Run(kind, func(t *testing.T) {
			db, _ := newAuditTestDatabase(t, dialect, os.Getenv("TEST_"+strings.ToUpper(dialect)+"_DSN"))
			if kind == "upgrade" {
				require.NoError(t, db.AutoMigrate(&releasedPAT{}))
				require.NoError(t, db.Create(&releasedPAT{TokenHash: "before-upgrade"}).Error)
			}
			require.NoError(t, db.AutoMigrate(&model.UserAccessToken{}))
			token := model.UserAccessToken{TokenHash: "archived"}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, db.Delete(&token).Error)
			require.NoError(t, db.AutoMigrate(&model.UserAccessToken{}))
			var archived model.UserAccessToken
			require.NoError(t, db.Unscoped().First(&archived, token.Id).Error)
			require.True(t, archived.DeletedAt.Valid)
			require.Error(t, db.Create(&model.UserAccessToken{TokenHash: "archived"}).Error)
			require.True(t, db.Migrator().HasIndex(&token, "DeletedAt"))
			if kind == "upgrade" {
				var live model.UserAccessToken
				require.NoError(t, db.Where("token_hash = ?", "before-upgrade").First(&live).Error)
				require.False(t, live.DeletedAt.Valid)
			}
		})
	}
}
