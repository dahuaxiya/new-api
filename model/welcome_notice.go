package model

import (
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const welcomeWeek = 7 * 24 * 60 * 60
const welcomeVisitLimit = 10

// WelcomeNoticeState is independent of user profile saves. Positive keys hold at most ten canonical UUIDs.
// Key -1 stores the first deployment time; restarting a server must not enroll old accounts again.
type WelcomeNoticeState struct {
	UserID    int    `gorm:"primaryKey;autoIncrement:false"`
	RolloutAt int64  `gorm:"not null"`
	Visits    string `gorm:"type:varchar(370);not null"`
}

// migrateWelcomeNotice records the first activation once, including during rolling upgrades.
func migrateWelcomeNotice(db *gorm.DB, now int64) error {
	if err := db.AutoMigrate(&WelcomeNoticeState{}); err != nil {
		return err
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&WelcomeNoticeState{UserID: -1, RolloutAt: now}).Error
}

// RecordWelcomeVisit returns whether to display the notice for this authenticated visit.
// The caller supplies a canonical UUID stable across retries and route changes, and server time in seconds.
func RecordWelcomeVisit(db *gorm.DB, userID int, visit string, now int64) (bool, error) {
	var u User
	if err := db.Select("created_at").Where("id = ?", userID).Take(&u).Error; err != nil {
		return false, err
	}
	var activation WelcomeNoticeState
	if err := db.Where("user_id = ?", -1).Take(&activation).Error; err != nil {
		return false, err
	}
	// Only users new at activation or registered since qualify. Older accounts retain the contact in notifications.
	if u.CreatedAt <= 0 || u.CreatedAt <= activation.RolloutAt-welcomeWeek {
		return false, nil
	}
	firstWeek := now < u.CreatedAt+welcomeWeek
	for {
		var state WelcomeNoticeState
		err := db.Where("user_id = ?", userID).Limit(1).Find(&state).Error
		if err != nil {
			return false, err
		}
		if state.UserID == 0 {
			// Two devices can arrive together; only one initializes the row, and both then read it back.
			if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&WelcomeNoticeState{UserID: userID, Visits: visit}).Error; err != nil {
				return false, err
			}
			continue
		}
		ids := strings.Split(state.Visits, ",")
		if slices.Contains(ids, visit) {
			return true, nil
		}
		if len(ids) >= welcomeVisitLimit {
			return firstWeek, nil
		}
		// Compare-and-swap prevents two simultaneous visits from sharing the tenth slot. A loser rereads;
		// every competing successful update consumes one of the remaining slots, so retries are bounded.
		result := db.Model(&WelcomeNoticeState{}).Where("user_id = ? AND visits = ?", userID, state.Visits).Update("visits", state.Visits+","+visit)
		if result.Error != nil {
			return false, result.Error
		}
		if result.RowsAffected == 1 {
			return true, nil
		}
	}
}
