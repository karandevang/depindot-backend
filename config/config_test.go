package config

import "testing"

func TestWorkerRewardMicros(t *testing.T) {
	cases := map[string]int64{
		"":       80_000, // default $0.08
		"0.08":   80_000,
		"0.0015": 1_500, // sub-cent prices are exact
		"1":      1_000_000,
		"0":      0,
		"abc":    80_000, // invalid -> default
		"-1":     80_000, // negative -> default
	}
	for in, want := range cases {
		t.Setenv("WORKER_REWARD_PER_TASK", in)
		if got := WorkerRewardMicros(); got != want {
			t.Errorf("WORKER_REWARD_PER_TASK=%q: got %d, want %d", in, got, want)
		}
	}
}
