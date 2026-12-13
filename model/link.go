package model

import (
	"time"

	"gorm.io/gorm"
)

type Link struct {
	gorm.Model

	UserID           uint      `gorm:"not null"`
	OriginalURL      string    `gorm:"type:text;not null"`
	ShortURL         string    `gorm:"type:text;not null;uniqueIndex"`
	ExpirationDate   time.Time `gorm:"type:timestamp;not null"`

	User User
}
