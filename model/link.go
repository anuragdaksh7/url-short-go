package model

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Link struct {
	gorm.Model

	UserID           uuid.UUID `gorm:"type:uuid;index;not null"`

	User User
}
