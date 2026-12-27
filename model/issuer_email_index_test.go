package model

import (
	"database/sql"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
)

// TestIssuerEmailIndex 验证老表只读接入、换码后补齐、持久化、改邮箱和删除源账号。
func TestIssuerEmailIndex(t *testing.T) {
	old := DB
	defer func() { DB = old }()
	t.Setenv("SITE_MODE", "hosting")
	t.Setenv("SITE_SSO_ISSUER_URL", "https://issuer.example")
	t.Setenv("SITE_SSO_ISSUER_ID", "issuer")
	t.Setenv("SITE_SSO_CLIENT_ID", "retail")
	dir := t.TempDir()
	src := filepath.Join(dir, "issuer.db")
	idx := filepath.Join(dir, "index.db")
	writer, err := sql.Open("sqlite", src)
	require.NoError(t, err)
	defer writer.Close()
	exec := func(q string) { _, err := writer.Exec(q); require.NoError(t, err) }
	exec(`CREATE TABLE users(id INTEGER PRIMARY KEY,email TEXT,deleted_at DATETIME)`)
	exec(`CREATE TABLE auth_flows(user_id INTEGER,provider TEXT,purpose TEXT,intent TEXT,consumed_at DATETIME)`)
	exec(`INSERT INTO users VALUES(1,'one@example.org',NULL),(2,'two@example.org',NULL)`)
	exec(`INSERT INTO auth_flows VALUES(1,'retail','site_sso_grant','login',CURRENT_TIMESTAMP),(2,'retail','site_sso_code','login',NULL)`)
	open := func() { require.NoError(t, OpenIssuerEmailIndex(idx, "file:"+src+"?mode=ro")) }
	lookup := func(id int) (string, error) {
		return SiteSSOEmailForClient("issuer", "retail", SiteSSOSubject("issuer", id))
	}
	open()
	require.Error(t, DB.Exec("UPDATE issuer.users SET email='forbidden'").Error)
	email, err := lookup(1)
	require.NoError(t, err)
	require.Equal(t, "one@example.org", email)
	_, err = lookup(2)
	require.Error(t, err)
	exec(`UPDATE auth_flows SET consumed_at=CURRENT_TIMESTAMP WHERE user_id=2`)
	require.NoError(t, RefreshIssuerEmailIndex())
	exec(`DELETE FROM auth_flows`)
	exec(`UPDATE users SET email='new@example.org' WHERE id=2`)
	pool, err := DB.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	open()
	pool, err = DB.DB()
	require.NoError(t, err)
	defer pool.Close()
	email, err = lookup(2)
	require.NoError(t, err)
	require.Equal(t, "new@example.org", email)
	exec(`UPDATE users SET deleted_at=CURRENT_TIMESTAMP WHERE id=2`)
	_, err = lookup(2)
	require.Error(t, err)
}
