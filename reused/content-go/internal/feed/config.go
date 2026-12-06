package feed

import (
	"errors"
	"strings"
	"time"
)

// WorkerConfig bounds the worker's database and goroutine activity.
type WorkerConfig struct {
	Owner                    string
	Workers                  int
	BatchSize                int
	LeaseDuration            time.Duration
	BatchTimeout             time.Duration
	MaxAttempts              int
	PollInterval             time.Duration
	RetryBackoffBase         time.Duration
	RetryBackoffCap          time.Duration
	MaxConsecutivePollErrors int
}

// Config is a short alias for WorkerConfig.
type Config = WorkerConfig

func DefaultWorkerConfig(owner string) WorkerConfig {
	return WorkerConfig{
		Owner:                    owner,
		Workers:                  4,
		BatchSize:                100,
		LeaseDuration:            60 * time.Second,
		BatchTimeout:             30 * time.Second,
		MaxAttempts:              5,
		PollInterval:             time.Second,
		RetryBackoffBase:         time.Second,
		RetryBackoffCap:          30 * time.Second,
		MaxConsecutivePollErrors: 5,
	}
}

func (c WorkerConfig) Validate() error {
	if strings.TrimSpace(c.Owner) == "" || len(c.Owner) > 128 {
		return errors.New("feed worker owner must contain 1 to 128 characters")
	}
	if c.Workers < 1 || c.Workers > 64 {
		return errors.New("feed worker workers must be between 1 and 64")
	}
	if c.BatchSize < 1 || c.BatchSize > 1000 {
		return errors.New("feed worker batch size must be between 1 and 1000")
	}
	if c.LeaseDuration <= 0 || c.LeaseDuration > time.Hour {
		return errors.New("feed worker lease duration must be positive and at most one hour")
	}
	if c.BatchTimeout <= 0 || c.BatchTimeout >= c.LeaseDuration {
		return errors.New("feed worker batch timeout must be positive and shorter than the lease")
	}
	if c.MaxAttempts < 1 || c.MaxAttempts > 100 {
		return errors.New("feed worker max attempts must be between 1 and 100")
	}
	if c.PollInterval <= 0 || c.PollInterval > 5*time.Minute {
		return errors.New("feed worker poll interval must be positive and at most five minutes")
	}
	if c.RetryBackoffBase <= 0 || c.RetryBackoffCap < c.RetryBackoffBase || c.RetryBackoffCap > 24*time.Hour {
		return errors.New("feed worker retry backoff cap must be at least the positive base and at most 24 hours")
	}
	if c.MaxConsecutivePollErrors < 1 || c.MaxConsecutivePollErrors > 100 {
		return errors.New("feed worker poll error limit must be between 1 and 100")
	}
	return nil
}
