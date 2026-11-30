package db

import (
	"fmt"
	"log"
	"os"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// dsn prefers DATABASE_URL and falls back to individual DB_* env vars.
func dsn() string {
	if url := os.Getenv("DATABASE_URL"); url != "" {
		return url
	}
	sslMode := getenv("DB_SSLMODE", "prefer")
	fmt.Println("the sslmode:=", sslMode)
	return fmt.Sprintf(
		"host=%s user=%s password=%s dbname=%s port=%s sslmode=%s",
		mustGetenv("DB_HOST"),
		mustGetenv("DB_USER"),
		mustGetenv("DB_PASSWORD"),
		mustGetenv("DB_NAME"),
		getenv("DB_PORT", "5432"),
		sslMode,
	)
}

func mustGetenv(key string) string {
	return os.Getenv(key)
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func Connect() *gorm.DB {
	var db *gorm.DB
	var err error

	// Retry logic with exponential backoff
	maxRetries := 5
	for i := 0; i < maxRetries; i++ {
		db, err = gorm.Open(postgres.Open(dsn()), &gorm.Config{})
		if err == nil {
			log.Println("✅ Database connected successfully")
			break
		}

		waitTime := time.Duration(i+1) * 2 * time.Second
		log.Printf("⚠️  Database connection failed (attempt %d/%d): %v. Retrying in %v...",
			i+1, maxRetries, err, waitTime)

		if i < maxRetries-1 {
			time.Sleep(waitTime)
		}
	}

	if err != nil {
		log.Fatalf("❌ Failed to connect to database after %d attempts: %v", maxRetries, err)
	}
	return db
}
