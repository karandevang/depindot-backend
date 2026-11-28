package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Worker represents a device contributing compute power
type Worker struct {
	ID       uuid.UUID `gorm:"type:uuid;primary_key" json:"id"`
	DeviceID string    `gorm:"type:varchar(100);unique;not null" json:"device_id"`
	// SHA-256 (hex) of the worker's secret token. The token itself is shown
	// once at registration and never stored. Nil for workers registered
	// before tokens existed; they get one on their next register call.
	TokenHash       *string   `gorm:"type:char(64);uniqueIndex" json:"-"`
	ReputationScore int       `gorm:"default:100" json:"reputation_score"`
	IsFlagged       bool      `gorm:"default:false" json:"is_flagged"`
	TotalTasks      int       `gorm:"default:0" json:"total_tasks"`
	CorrectTasks    int       `gorm:"default:0" json:"correct_tasks"`
	LastSeen        time.Time `json:"last_seen"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	// Relations
	Results []Result `gorm:"foreignKey:WorkerID" json:"-"`
}

// BeforeCreate hook sets UUID before creating worker
func (worker *Worker) BeforeCreate(tx *gorm.DB) error {
	if worker.ID == uuid.Nil {
		worker.ID = uuid.New()
	}
	return nil
}

// TableName specifies the table name
func (Worker) TableName() string {
	return "workers"
}

// UpdateReputation updates worker reputation score
func (worker *Worker) UpdateReputation(correct bool) {
	worker.TotalTasks++

	if correct {
		worker.CorrectTasks++
		worker.ReputationScore += 5
		if worker.ReputationScore > 100 {
			worker.ReputationScore = 100
		}
	} else {
		worker.ReputationScore -= 10
		if worker.ReputationScore < 0 {
			worker.ReputationScore = 0
		}

		// Flag worker if reputation drops below 30
		if worker.ReputationScore < 30 {
			worker.IsFlagged = true
		}
	}
}
