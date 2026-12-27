package model

import (
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// OpenIssuerEmailIndex 仅用于独立查询进程启动。主库必须只读挂载，索引库仅保存客户端、主体与用户 ID。
func OpenIssuerEmailIndex(indexPath, issuerURI string) error {
	db, err := gorm.Open(sqlite.Open(indexPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	// ATTACH 和临时视图都只在当前连接可见，不能让连接池把后续查询发到其他连接。
	pool.SetMaxOpenConns(1)
	if err = db.AutoMigrate(&ExternalIdentityClaim{}); err != nil {
		return err
	}
	if err = db.Exec("ATTACH DATABASE ? AS issuer", issuerURI).Error; err != nil {
		return err
	}
	// 旧版物理清理授权，表中没有 deleted_at。新版必须保留软删除过滤，避免恢复已删除的记录。
	var n int64
	if err = db.Raw("SELECT count(*) FROM pragma_table_info('auth_flows','issuer') WHERE name='deleted_at'").Scan(&n).Error; err != nil {
		return err
	}
	deleted := "NULL"
	if n == 1 {
		deleted = "deleted_at"
	}
	if err = db.Exec("CREATE TEMP VIEW auth_flows AS SELECT user_id,provider,purpose,intent,consumed_at," + deleted + " AS deleted_at FROM issuer.auth_flows").Error; err != nil {
		return err
	}
	if err = db.Exec("CREATE TEMP VIEW users AS SELECT id,email,deleted_at FROM issuer.users").Error; err != nil {
		return err
	}
	DB = db
	return RefreshIssuerEmailIndex()
}

// RefreshIssuerEmailIndex 只在独立进程补充旧版换码记录，邮箱每次都从只读身份源读取。
func RefreshIssuerEmailIndex() error { return initializeSiteSSOIssuedClaims() }
