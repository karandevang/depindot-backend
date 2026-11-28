package database

import (
	"fmt"
	"log"
	"os"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/karanhassan/depindot-mvp/models"
)

// DB is the global database instance
var DB *gorm.DB

// Connect establishes database connection
func Connect() {
	var err error

	// Build connection string
	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		os.Getenv("DB_HOST"),
		os.Getenv("DB_PORT"),
		os.Getenv("DB_USER"),
		os.Getenv("DB_PASSWORD"),
		os.Getenv("DB_NAME"),
	)

	// Configure GORM logger
	gormConfig := &gorm.Config{
		Logger: logger.Default.LogMode(logger.Info),
		NowFunc: func() time.Time {
			return time.Now().UTC()
		},
	}

	// Connect to database
	DB, err = gorm.Open(postgres.Open(dsn), gormConfig)
	if err != nil {
		log.Fatal("❌ Failed to connect to database:", err)
	}

	// Get underlying SQL database
	sqlDB, err := DB.DB()
	if err != nil {
		log.Fatal("❌ Failed to get database instance:", err)
	}

	// Set connection pool settings
	sqlDB.SetMaxIdleConns(10)
	sqlDB.SetMaxOpenConns(100)
	sqlDB.SetConnMaxLifetime(time.Hour)

	log.Println("✅ Database connected successfully")
}

// Migrate runs auto-migrations for all models
func Migrate() {
	log.Println("🔄 Running database migrations...")

	err := DB.AutoMigrate(
		&models.Task{},
		&models.Worker{},
		&models.Result{},
		&models.Customer{},
	)

	if err != nil {
		log.Fatal("❌ Failed to migrate database:", err)
	}

	log.Println("✅ Database migrated successfully")

	// Print table info
	printTableInfo()
}

// printTableInfo displays created tables
func printTableInfo() {
	var tables []string

	// Get all table names
	DB.Raw("SELECT tablename FROM pg_tables WHERE schemaname = 'public'").Scan(&tables)

	log.Printf("📊 Created tables: %v\n", tables)
}

// Seed creates initial test data (optional)
func Seed() {
	log.Println("🌱 Seeding database with test data...")

	// Check if data already exists
	var count int64
	DB.Model(&models.Task{}).Count(&count)

	if count > 0 {
		log.Println("⚠️  Database already has data, skipping seed")
		return
	}

	// Create a test task
	testTask := models.Task{
		TaskData:        "Hello, world! This is a test sentence for embedding generation.",
		ModelType:       "text-embedding",
		Status:          "pending",
		RequiredWorkers: 3,
		IsCanary:        false,
	}

	if err := DB.Create(&testTask).Error; err != nil {
		log.Println("⚠️  Failed to seed test task:", err)
	} else {
		log.Printf("✅ Created test task with ID: %s\n", testTask.ID)
	}
}

// GetDB returns the database instance
func GetDB() *gorm.DB {
	return DB
}

// Close closes the database connection
func Close() {
	sqlDB, err := DB.DB()
	if err != nil {
		log.Println("⚠️  Failed to get database instance for closing")
		return
	}

	if err := sqlDB.Close(); err != nil {
		log.Println("⚠️  Failed to close database:", err)
	} else {
		log.Println("✅ Database connection closed")
	}
}
