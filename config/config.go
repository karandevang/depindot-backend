package config

import (
	"log"
	"math"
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

// CanaryRate is the chance (0..1) that next-task serves a known-answer canary
// instead of a normal task (CANARY_RATE, default 0.1).
func CanaryRate() float64 {
	v := os.Getenv("CANARY_RATE")
	if v == "" {
		return 0.1
	}
	r, err := strconv.ParseFloat(v, 64)
	if err != nil || r < 0 || r > 1 {
		log.Printf("⚠️  Ignoring invalid CANARY_RATE=%q, using 0.1\n", v)
		return 0.1
	}
	return r
}

// WorkerRewardMicros is what a worker earns per verified-correct result, in
// millionths of a dollar. Set WORKER_REWARD_PER_TASK in dollars (default "0.08").
func WorkerRewardMicros() int64 {
	const def = 80_000
	v := os.Getenv("WORKER_REWARD_PER_TASK")
	if v == "" {
		return def
	}
	dollars, err := strconv.ParseFloat(v, 64)
	if err != nil || dollars < 0 {
		log.Printf("⚠️  Ignoring invalid WORKER_REWARD_PER_TASK=%q, using $0.08\n", v)
		return def
	}
	return int64(math.Round(dollars * 1_000_000))
}

// MicrosToDollars converts a micro-dollar amount for display in JSON.
func MicrosToDollars(micros int64) float64 {
	return float64(micros) / 1_000_000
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
