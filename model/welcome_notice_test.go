package model

import (
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// TestWelcomeNotice verifies fresh and upgrade activation, retry identity, and the last slot across devices.
// External DSNs must point to empty disposable databases owned by this test.
func TestWelcomeNotice(t *testing.T) {
	for _, engine := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			var dial gorm.Dialector
			switch engine {
			case "sqlite":
				dial = sqlite.Open(t.TempDir() + "/welcome.db")
			case "mysql":
				dsn := os.Getenv("WELCOME_TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("no isolated MySQL DSN")
				}
				dial = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("WELCOME_TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("no isolated PostgreSQL DSN")
				}
				dial = postgres.Open(dsn)
			}
			db, err := gorm.Open(dial)
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { pool.Close() })
			if engine == "sqlite" {
				pool.SetMaxOpenConns(1)
			}
			versionQuery := "SELECT version()"
			if engine == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Log(version)
			const start = int64(1800000000)
			for _, upgrade := range []bool{false, true} {
				t.Run(fmt.Sprintf("upgrade=%t", upgrade), func(t *testing.T) {
					require.False(t, db.Migrator().HasTable(&User{}), "use a fresh dedicated database")
					require.NoError(t, db.AutoMigrate(&User{}))
					t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&WelcomeNoticeState{}, &User{})) })
					if upgrade {
						require.NoError(t, db.Create(&User{Id: 3, Username: "old", AffCode: "old", CreatedAt: start - welcomeWeek}).Error)
					}
					require.NoError(t, migrateWelcomeNotice(db, start))
					require.NoError(t, migrateWelcomeNotice(db, start+2*welcomeWeek))
					if upgrade {
						show, err := RecordWelcomeVisit(db, 3, uuid.NewString(), start)
						require.NoError(t, err)
						require.False(t, show)
					}
					require.NoError(t, db.Create(&User{Id: 5, Username: "new", AffCode: "new", CreatedAt: start + 1}).Error)
					require.NoError(t, db.Create(&User{Id: 7, Username: "recent", AffCode: "recent", CreatedAt: start - 1}).Error)
					// A new account can make its first visit after a week. Retrying each visit cannot consume the next slot.
					now := start + welcomeWeek + 1
					for range 9 {
						key := uuid.NewString()
						for range 2 {
							visible, err := RecordWelcomeVisit(db, 5, key, now)
							require.NoError(t, err)
							require.True(t, visible)
						}
					}
					var wg sync.WaitGroup
					var flags [2]bool
					var errors [2]error
					for i := range 2 {
						wg.Go(func() { flags[i], errors[i] = RecordWelcomeVisit(db, 5, uuid.NewString(), now) })
					}
					wg.Wait()
					require.NoError(t, errors[0])
					require.NoError(t, errors[1])
					require.NotEqual(t, flags[0], flags[1])
					// A recent pre-upgrade account still sees visits 11 and 12 before seven days, but not at the exact boundary.
					for range 12 {
						visible, err := RecordWelcomeVisit(db, 7, uuid.NewString(), start+welcomeWeek-2)
						require.NoError(t, err)
						require.True(t, visible)
					}
					visible, err := RecordWelcomeVisit(db, 7, uuid.NewString(), start+welcomeWeek-1)
					require.NoError(t, err)
					require.False(t, visible)
				})
			}
		})
	}
}
