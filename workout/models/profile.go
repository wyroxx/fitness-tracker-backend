package models

import "time"

// ProfileRevision is incremented in the same transaction as a training mutation.
type ProfileRevision struct {
	UserID   uint   `gorm:"primaryKey;autoIncrement:false"`
	Revision uint64 `gorm:"not null;default:0"`
}

// Insight jobs survive restarts; rate_limit rows contain only quota metadata.
// A conditional lease prevents two workers publishing an insight.
type CoachJob struct {
	ID           string  `gorm:"primaryKey;size:64"`
	UserID       uint    `gorm:"not null;index"`
	Kind         string  `gorm:"not null"`
	CacheKey     *string `gorm:"uniqueIndex"`
	Status       string  `gorm:"not null;index"`
	Timezone     string
	Locale       string
	DataRevision string
	ContextJSON  string `gorm:"type:text"`
	Text         string `gorm:"type:text"`
	EvidenceJSON string `gorm:"type:text"`
	ErrorCode    string
	IsStale      bool `gorm:"not null;default:false"`
	LeaseToken   string
	LeaseUntil   time.Time `gorm:"index"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	GeneratedAt  *time.Time
}
