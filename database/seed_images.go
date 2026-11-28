package database

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"log"

	"github.com/karanhassan/depindot-mvp/models"
)

// SeedImageTasks makes sure there are pending image_classification tasks so a
// phone worker has real work on a fresh setup. It only adds tasks when no
// pending image_classification task exists, so restarts don't pile them up.
func SeedImageTasks() {
	var pending int64
	DB.Model(&models.Task{}).
		Where("model_type = ? AND status = ?", "image_classification", "pending").
		Count(&pending)
	if pending > 0 {
		log.Printf("⚠️  %d pending image_classification task(s) already queued, skipping image seed\n", pending)
		return
	}

	palettes := [][2]color.RGBA{
		{{34, 85, 170, 255}, {220, 180, 60, 255}},
		{{20, 120, 60, 255}, {240, 240, 240, 255}},
		{{150, 40, 40, 255}, {30, 30, 30, 255}},
	}
	for i, p := range palettes {
		data, err := syntheticJPEGBase64(p[0], p[1])
		if err != nil {
			log.Println("⚠️  Failed to build seed image:", err)
			return
		}
		task := models.Task{
			TaskData:        data,
			ModelType:       "image_classification",
			Status:          "pending",
			RequiredWorkers: 3,
		}
		if err := DB.Create(&task).Error; err != nil {
			log.Println("⚠️  Failed to seed image task:", err)
			return
		}
		log.Printf("✅ Seeded image_classification task %d: %s\n", i+1, task.ID)
	}
}

// syntheticJPEGBase64 draws a 224x224 test image (background + centred square)
// and returns it as a Base64-encoded JPEG, the format the Android worker decodes.
func syntheticJPEGBase64(bg, fg color.RGBA) (string, error) {
	const size = 224
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			c := bg
			if x > 56 && x < 168 && y > 56 && y < 168 {
				c = fg
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
