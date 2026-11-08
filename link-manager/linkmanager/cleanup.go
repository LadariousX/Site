package linkmanager

import (
	"log"
	"time"

	"site/link-manager/models"

	"gorm.io/gorm"
)

// RequestRetentionDays is how long a link's request log is kept.
const RequestRetentionDays = 90

// RequestRetention is RequestRetentionDays as a duration.
const RequestRetention = RequestRetentionDays * 24 * time.Hour

// DeleteLink removes a link's database row (cascading to its LinkFile
// children) and, for file-mode links, its on-disk upload folder. Shared by
// the expiry sweep below and the account page's explicit delete action.
func DeleteLink(db *gorm.DB, link models.Link) error {
	if link.Type == models.LinkTypeFile {
		if err := RemoveLinkDir(link.ID); err != nil {
			log.Printf("link-manager: failed to remove files for link %d (alias %q): %v", link.ID, link.AliasString(), err)
		}
	}
	return db.Unscoped().Delete(&models.Link{}, link.ID).Error
}

// CleanupExpired removes every expired link via DeleteLink.
//
// This is a housekeeping pass only, not the authoritative expiration gate —
// the access handler independently checks ExpiresAt on every request, since
// a link can be expired but not yet swept by this ticker.
func CleanupExpired(db *gorm.DB) error {
	var expired []models.Link
	if err := db.Where("expires_at < ?", time.Now()).Find(&expired).Error; err != nil {
		return err
	}

	for _, link := range expired {
		if err := DeleteLink(db, link); err != nil {
			log.Printf("link-manager cleanup: failed to delete link %d (alias %q): %v", link.ID, link.AliasString(), err)
		}
	}

	return nil
}

// CleanupOldRequests removes request logs older than RequestRetention.
func CleanupOldRequests(db *gorm.DB) error {
	return db.Where("created_at < ?", time.Now().Add(-RequestRetention)).Delete(&models.LinkRequest{}).Error
}

// ScheduleCleanup runs CleanupExpired and CleanupOldRequests on a repeating
// interval in the background.
func ScheduleCleanup(db *gorm.DB, interval time.Duration) {
	ticker := time.NewTicker(interval)
	go func() {
		for range ticker.C {
			if err := CleanupExpired(db); err != nil {
				log.Printf("link-manager cleanup failed: %v", err)
			}
			if err := CleanupOldRequests(db); err != nil {
				log.Printf("link-manager request log cleanup failed: %v", err)
			}
		}
	}()
	log.Printf("link-manager: scheduled expired-link and request log cleanup every %v", interval)
}
