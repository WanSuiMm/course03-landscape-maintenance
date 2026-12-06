package feed

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"searchforge.local/content-go/internal/platform"
)

// StatsSnapshot contains low-cardinality counters. It never includes job IDs,
// lease tokens, owner names, or database details.
type StatsSnapshot struct {
	Claimed      uint64 `json:"claimed"`
	Completed    uint64 `json:"completed"`
	Batches      uint64 `json:"batches"`
	Materialized int64  `json:"materialized"`
	Errors       uint64 `json:"errors"`
	LostLease    uint64 `json:"lost_lease"`
	Active       int64  `json:"active"`
}

type counters struct {
	claimed      atomic.Uint64
	completed    atomic.Uint64
	batches      atomic.Uint64
	materialized atomic.Int64
	errors       atomic.Uint64
	lostLease    atomic.Uint64
	active       atomic.Int64
}

type Worker struct {
	repo   platform.FanoutRepository
	config WorkerConfig
	stats  counters
}

func New(repo platform.FanoutRepository, config WorkerConfig) (*Worker, error) {
	if repo == nil {
		return nil, errors.New("feed worker repository is required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Worker{repo: repo, config: config}, nil
}

func (w *Worker) Snapshot() StatsSnapshot {
	return StatsSnapshot{
		Claimed:      w.stats.claimed.Load(),
		Completed:    w.stats.completed.Load(),
		Batches:      w.stats.batches.Load(),
		Materialized: w.stats.materialized.Load(),
		Errors:       w.stats.errors.Load(),
		LostLease:    w.stats.lostLease.Load(),
		Active:       w.stats.active.Load(),
	}
}

// Run claims at most one job per configured worker slot. A canceled batch is
// left leased for restart recovery because its commit outcome may be unknown.
func (w *Worker) Run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("feed worker context is required")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan platform.FanoutJob, w.config.Workers)
	slots := make(chan struct{}, w.config.Workers)
	var workers sync.WaitGroup
	workers.Add(w.config.Workers)
	for i := 0; i < w.config.Workers; i++ {
		go func() {
			defer workers.Done()
			for job := range jobs {
				w.stats.active.Add(1)
				w.executeJob(runCtx, job)
				w.stats.active.Add(-1)
				<-slots
			}
		}()
	}

	runErr := w.dispatch(runCtx, jobs, slots)
	if runErr != nil {
		cancel()
	}
	close(jobs)
	workers.Wait()
	return runErr
}

func (w *Worker) dispatch(ctx context.Context, jobs chan<- platform.FanoutJob, slots chan struct{}) error {
	consecutiveErrors := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case slots <- struct{}{}:
		}

		claimCtx, cancelClaim := context.WithTimeout(ctx, w.config.BatchTimeout)
		job, err := w.repo.ClaimFanout(claimCtx, w.config.Owner, w.config.LeaseDuration, w.config.MaxAttempts)
		cancelClaim()
		if err != nil {
			<-slots
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, platform.ErrNoJobs) {
				consecutiveErrors = 0
				if !wait(ctx, w.config.PollInterval) {
					return nil
				}
				continue
			}

			w.stats.errors.Add(1)
			consecutiveErrors++
			if consecutiveErrors >= w.config.MaxConsecutivePollErrors {
				return errors.New("feed worker stopped after repeated repository errors")
			}
			if !wait(ctx, w.backoff(consecutiveErrors)) {
				return nil
			}
			continue
		}

		consecutiveErrors = 0
		w.stats.claimed.Add(1)
		select {
		case jobs <- job:
		case <-ctx.Done():
			// The claim remains leased and can be recovered after expiry.
			<-slots
			return nil
		}
	}
}

func (w *Worker) executeJob(ctx context.Context, job platform.FanoutJob) {
	defer func() {
		if recover() != nil {
			w.stats.errors.Add(1)
			if ctx.Err() == nil {
				w.recordFailure(ctx, job, "worker_panic")
			}
		}
	}()
	w.processJob(ctx, job)
}

func (w *Worker) processJob(ctx context.Context, job platform.FanoutJob) {
	for {
		if ctx.Err() != nil {
			return
		}

		batchCtx, cancel := context.WithTimeout(ctx, w.config.BatchTimeout)
		w.stats.batches.Add(1)
		result, err := w.repo.ProcessFanoutBatch(batchCtx, job, w.config.BatchSize, w.config.LeaseDuration)
		batchTimedOut := errors.Is(batchCtx.Err(), context.DeadlineExceeded)
		parentCanceled := ctx.Err() != nil
		cancel()

		if err != nil {
			if errors.Is(err, platform.ErrLostLease) {
				w.stats.lostLease.Add(1)
				return
			}
			if parentCanceled || batchTimedOut || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				// Do not mutate the job after an interrupted batch: its commit status
				// may be uncertain, so let lease expiry and the durable cursor recover it.
				return
			}

			w.stats.errors.Add(1)
			w.recordFailure(ctx, job, "batch_error")
			return
		}

		if result.Inserted > 0 {
			w.stats.materialized.Add(result.Inserted)
		}
		if result.Done {
			w.stats.completed.Add(1)
			return
		}
		if parentCanceled || ctx.Err() != nil {
			return
		}
		if result.Inserted <= 0 && !wait(ctx, w.config.PollInterval) {
			return
		}
	}
}

func (w *Worker) recordFailure(ctx context.Context, job platform.FanoutJob, code string) {
	if ctx.Err() != nil {
		return
	}
	defer func() {
		if recover() != nil {
			w.stats.errors.Add(1)
		}
	}()

	failCtx, cancel := context.WithTimeout(ctx, w.config.BatchTimeout)
	err := w.repo.FailFanout(failCtx, job, code, w.backoff(job.Attempts), w.config.MaxAttempts)
	cancel()
	if err == nil {
		return
	}
	if errors.Is(err, platform.ErrLostLease) {
		w.stats.lostLease.Add(1)
		return
	}
	w.stats.errors.Add(1)
}

func (w *Worker) backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := w.config.RetryBackoffBase
	for i := 1; i < attempt && delay < w.config.RetryBackoffCap; i++ {
		if delay > w.config.RetryBackoffCap/2 {
			return w.config.RetryBackoffCap
		}
		delay *= 2
	}
	if delay > w.config.RetryBackoffCap {
		return w.config.RetryBackoffCap
	}
	return delay
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
