package config

import (
	"log"
	"os"
	"strconv"
	"time"

	"github.com/joho/godotenv"
)

// LoadEnv loads environment variables from .env file
func LoadEnv() {
	err := godotenv.Load()
	if err != nil {
		log.Println("⚠️  No .env file found, using system environment variables")
	} else {
		log.Println("✅ Environment variables loaded from .env")
	}
}

// LeaseTTL is how long a worker may hold a task before it goes back in the
// queue (LEASE_TTL_SECONDS, default 60).
func LeaseTTL() time.Duration {
	return secondsEnv("LEASE_TTL_SECONDS", 60)
}

// LeaseReapInterval is how often expired leases are swept back to pending
// (LEASE_REAP_INTERVAL_SECONDS, default 15).
func LeaseReapInterval() time.Duration {
	return secondsEnv("LEASE_REAP_INTERVAL_SECONDS", 15)
}

func secondsEnv(key string, def int) time.Duration {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
		log.Printf("⚠️  Ignoring invalid %s=%q, using %ds\n", key, v, def)
	}
	return time.Duration(def) * time.Second
}
