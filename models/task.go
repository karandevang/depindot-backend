package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Task represents an AI inference task
type Task struct {
	ID        uuid.UUID `gorm:"type:uuid;primary_key" json:"id"`
	TaskData  string    `gorm:"type:text;not null" json:"task_data"`
	ModelType string    `gorm:"type:varchar(50);not null" json:"model_type"`
	// pending -> assigned -> (pending until RequiredWorkers results) -> processing
	// -> verified (majority agreed) | unresolved (no majority even at the max).
	// Canary tasks stay pending: every worker can answer each one once.
	Status       string  `gorm:"type:varchar(20);default:'pending'" json:"status"`
	IsCanary     bool    `gorm:"default:false;index" json:"is_canary"`
	CanaryAnswer *string `gorm:"type:text" json:"-"` // Hidden from JSON
	// Customer who created the task; nil for system tasks (seeds, canaries).
	CustomerID *uuid.UUID `gorm:"type:uuid;index" json:"customer_id"`
	// Agreed answer once verified (the majority label).
	ConsensusResult *string `gorm:"type:text" json:"consensus_result"`
	RequiredWorkers int     `gorm:"default:3" json:"required_workers"`

	// Lease: set while a worker holds the task (status "assigned").
	// If the lease expires without a submit, the reaper puts the task back
	// to "pending" so another worker can take it.
	AssignedWorkerID *uuid.UUID `gorm:"type:uuid;index" json:"assigned_worker_id"`
	LeaseExpiresAt   *time.Time `gorm:"index" json:"lease_expires_at"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Relations
	Results []Result `gorm:"foreignKey:TaskID" json:"-"`
}

// BeforeCreate hook sets UUID before creating task
func (task *Task) BeforeCreate(tx *gorm.DB) error {
	if task.ID == uuid.Nil {
		task.ID = uuid.New()
	}
	return nil
}

// TableName specifies the table name
func (Task) TableName() string {
	return "tasks"
}
