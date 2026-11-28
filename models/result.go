package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Result represents a worker's submission for a task
type Result struct {
	ID          uuid.UUID  `gorm:"type:uuid;primary_key" json:"id"`
	TaskID      uuid.UUID  `gorm:"type:uuid;not null;index" json:"task_id"`
	WorkerID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"worker_id"`
	// Worker output. image_classification: JSON like
	// {"label":"envelope","confidence":0.41,"top":[{"label":"envelope","score":0.41},...]};
	// plain label strings from older app versions are also accepted.
	ResultData string `gorm:"type:text;not null" json:"result_data"`
	// What the worker earned for this result, in millionths of a dollar
	// (80000 = $0.08). Integer so sub-cent rewards never hit float rounding.
	RewardMicros int64      `gorm:"not null;default:0" json:"reward_micros"`
	IsVerified   bool       `gorm:"default:false" json:"is_verified"`
	IsCorrect   *bool      `gorm:"default:null" json:"is_correct"` // null until verified
	SubmittedAt time.Time  `json:"submitted_at"`
	VerifiedAt  *time.Time `json:"verified_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	// Relations
	Task   Task   `gorm:"foreignKey:TaskID" json:"-"`
	Worker Worker `gorm:"foreignKey:WorkerID" json:"-"`
}

// BeforeCreate hook sets UUID and submitted time
func (result *Result) BeforeCreate(tx *gorm.DB) error {
	if result.ID == uuid.Nil {
		result.ID = uuid.New()
	}
	if result.SubmittedAt.IsZero() {
		result.SubmittedAt = time.Now()
	}
	return nil
}

// TableName specifies the table name
func (Result) TableName() string {
	return "results"
}
