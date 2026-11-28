// Package admin holds operator actions: issuing customer API keys and
// creating canary (known-answer) tasks. Used by cmd/admin.
package admin

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/karanhassan/depindot-mvp/auth"
	"github.com/karanhassan/depindot-mvp/models"
)

// CreateCustomer creates a customer and returns its API key. The key is
// returned only here; the database keeps a hash.
func CreateCustomer(db *gorm.DB, name string) (models.Customer, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return models.Customer{}, "", errors.New("customer name is required")
	}
	key, hash, err := auth.NewSecret(auth.CustomerKeyPrefix)
	if err != nil {
		return models.Customer{}, "", err
	}
	c := models.Customer{Name: name, APIKeyHash: hash, APIKeyPrefix: key[:12]}
	if err := db.Create(&c).Error; err != nil {
		return models.Customer{}, "", err
	}
	return c, key, nil
}

// AddCanary creates a canary task from raw image bytes and its known label.
func AddCanary(db *gorm.DB, image []byte, answer, modelType string) (models.Task, error) {
	answer = strings.TrimSpace(answer)
	if len(image) == 0 || answer == "" {
		return models.Task{}, errors.New("image and answer are required")
	}
	return createCanary(db, base64.StdEncoding.EncodeToString(image), answer, modelType)
}

// CanaryFromTask turns a verified system task (no customer) into a canary,
// using its consensus answer. Customer tasks are refused: their data must not
// be shown to other workers as tests.
func CanaryFromTask(db *gorm.DB, taskID uuid.UUID) (models.Task, error) {
	var src models.Task
	if err := db.First(&src, "id = ?", taskID).Error; err != nil {
		return models.Task{}, fmt.Errorf("task %s: %w", taskID, err)
	}
	if src.CustomerID != nil {
		return models.Task{}, errors.New("refusing to reuse a customer's task as a canary")
	}
	if src.Status != "verified" || src.ConsensusResult == nil {
		return models.Task{}, fmt.Errorf("task %s is %s, not verified", taskID, src.Status)
	}
	return createCanary(db, src.TaskData, *src.ConsensusResult, src.ModelType)
}

func createCanary(db *gorm.DB, data, answer, modelType string) (models.Task, error) {
	if modelType == "" {
		modelType = "image_classification"
	}
	c := models.Task{
		TaskData:        data,
		ModelType:       modelType,
		Status:          "pending",
		RequiredWorkers: 1,
		IsCanary:        true,
		CanaryAnswer:    &answer,
	}
	return c, db.Create(&c).Error
}
