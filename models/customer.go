package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Customer is a company that submits tasks through the API.
type Customer struct {
	ID   uuid.UUID `gorm:"type:uuid;primary_key" json:"id"`
	Name string    `gorm:"type:varchar(200);not null" json:"name"`
	// SHA-256 (hex) of the API key; the key is shown once when created.
	APIKeyHash string `gorm:"type:char(64);uniqueIndex;not null" json:"-"`
	// First characters of the key (e.g. "dpk_a1b2c3d4") so a key can be
	// recognised in logs or a dashboard without revealing it.
	APIKeyPrefix string    `gorm:"type:varchar(20);not null" json:"api_key_prefix"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// BeforeCreate hook sets UUID before creating customer
func (c *Customer) BeforeCreate(tx *gorm.DB) error {
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	return nil
}

// TableName specifies the table name
func (Customer) TableName() string {
	return "customers"
}
