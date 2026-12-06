package feed

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"searchforge.local/content-go/internal/platform"
)

type failCall struct {
	job         platform.FanoutJob
	code        string
	backoff     time.Duration
	maxAttempts int
}

type fakeRepository struct {
	mu sync.Mutex

	jobs        []platform.FanoutJob
	claimErr    error
	claimCalls  int
	process     func(context.Context, platform.FanoutJob, int, time.Duration) (platform.BatchResult, error)
	failCalls   []failCall
	failErr     error
	processJobs []string
}

func (f *fakeRepository) ClaimFanout(ctx context.Context, _ string, _ time.Duration, _ int) (platform.FanoutJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claimCalls++
	if ctx.Err() != nil {
		return platform.FanoutJob{}, ctx.Err()
	}
	if f.claimErr != nil {
		return platform.FanoutJob{}, f.claimErr
	}
	if len(f.jobs) == 0 {
		return platform.FanoutJob{}, platform.ErrNoJobs
	}
	job := f.jobs[0]
	f.jobs = f.jobs[1:]
	return job, nil
}

func (f *fakeRepository) ProcessFanoutBatch(ctx context.Context, job platform.FanoutJob, batchSize int, lease time.Duration) (platform.BatchResult, error) {
	f.mu.Lock()
	f.processJobs = append(f.processJobs, job.ID)
	process := f.process
	f.mu.Unlock()
	if process == nil {
		return platform.BatchResult{Done: true}, nil
	}
	return process(ctx, job, batchSize, lease)
}

func (f *fakeRepository) FailFanout(_ context.Context, job platform.FanoutJob, code string, backoff time.Duration, maxAttempts int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failCalls = append(f.failCalls, failCall{job: job, code: code, backoff: backoff, maxAttempts: maxAttempts})
	return f.failErr
}

func (f *fakeRepository) snapshot() (claimCalls int, failCalls []failCall, processJobs []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.claimCalls, append([]failCall(nil), f.failCalls...), append([]string(nil), f.processJobs...)
}

func testConfig(workers int) WorkerConfig {
	cfg := DefaultWorkerConfig("test-worker")
	cfg.Workers = workers
	cfg.PollInterval = time.Millisecond
	cfg.BatchTimeout = 100 * time.Millisecond
	cfg.LeaseDuration = time.Second
	cfg.RetryBackoffBase = 5 * time.Millisecond
	cfg.RetryBackoffCap = 25 * time.Millisecond
	return cfg
}

func newTestWorker(t *testing.T, repo platform.FanoutRepository, cfg WorkerConfig) *Worker {
	t.Helper()
	w, err := New(repo, cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return w
}

func startRun(ctx context.Context, w *Worker) <-chan error {
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	return done
}

func awaitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for worker signal")
	}
}

func awaitRun(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for worker shutdown")
		return nil
	}
}

func TestWorkerKeepsClaimedJobsWithinPoolLimit(t *testing.T) {
	repo := &fakeRepository{jobs: []platform.FanoutJob{{ID: "one"}, {ID: "two"}, {ID: "three"}}}
	started := make(chan struct{}, 3)
	var active atomic.Int32
	var peak atomic.Int32
	repo.process = func(ctx context.Context, _ platform.FanoutJob, _ int, _ time.Duration) (platform.BatchResult, error) {
		current := active.Add(1)
		for old := peak.Load(); current > old && !peak.CompareAndSwap(old, current); old = peak.Load() {
		}
		started <- struct{}{}
		<-ctx.Done()
		active.Add(-1)
		return platform.BatchResult{}, ctx.Err()
	}

	w := newTestWorker(t, repo, testConfig(2))
	ctx, cancel := context.WithCancel(context.Background())
	done := startRun(ctx, w)
	awaitSignal(t, started)
	awaitSignal(t, started)
	cancel()
	if err := awaitRun(t, done); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got := peak.Load(); got > 2 || got != 2 {
		t.Fatalf("peak concurrent batches = %d, want 2", got)
	}
	if got := w.Snapshot().Claimed; got != 2 {
		t.Fatalf("claimed = %d, want 2", got)
	}
	_, fails, _ := repo.snapshot()
	if len(fails) != 0 {
		t.Fatalf("interrupted work recorded %d failures, want none", len(fails))
	}
}

func TestLostLeaseIsTerminalForCurrentClaim(t *testing.T) {
	finished := make(chan struct{}, 1)
	repo := &fakeRepository{
		jobs: []platform.FanoutJob{{ID: "leased", Attempts: 1}},
		process: func(context.Context, platform.FanoutJob, int, time.Duration) (platform.BatchResult, error) {
			finished <- struct{}{}
			return platform.BatchResult{}, platform.ErrLostLease
		},
	}
	w := newTestWorker(t, repo, testConfig(1))
	ctx, cancel := context.WithCancel(context.Background())
	done := startRun(ctx, w)
	awaitSignal(t, finished)
	cancel()
	if err := awaitRun(t, done); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got := w.Snapshot().LostLease; got != 1 {
		t.Fatalf("lost lease count = %d, want 1", got)
	}
	_, fails, _ := repo.snapshot()
	if len(fails) != 0 {
		t.Fatalf("lost lease mutated the claim with %d FailFanout calls", len(fails))
	}
}

func TestBatchTimeoutLeavesLeaseForRecovery(t *testing.T) {
	finished := make(chan struct{}, 1)
	repo := &fakeRepository{
		jobs: []platform.FanoutJob{{ID: "timed-out", Attempts: 1}},
		process: func(ctx context.Context, _ platform.FanoutJob, _ int, _ time.Duration) (platform.BatchResult, error) {
			<-ctx.Done()
			finished <- struct{}{}
			return platform.BatchResult{}, ctx.Err()
		},
	}
	cfg := testConfig(1)
	cfg.BatchTimeout = 10 * time.Millisecond
	w := newTestWorker(t, repo, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := startRun(ctx, w)
	awaitSignal(t, finished)
	cancel()
	if err := awaitRun(t, done); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	_, fails, _ := repo.snapshot()
	if len(fails) != 0 {
		t.Fatalf("timed out batch recorded %d failures, want lease recovery", len(fails))
	}
}

func TestBatchErrorFailsJobAndPoolContinues(t *testing.T) {
	processed := make(chan struct{}, 2)
	repo := &fakeRepository{
		jobs: []platform.FanoutJob{{ID: "broken", Attempts: 5}, {ID: "healthy", Attempts: 1}},
		process: func(_ context.Context, job platform.FanoutJob, _ int, _ time.Duration) (platform.BatchResult, error) {
			processed <- struct{}{}
			if job.ID == "broken" {
				return platform.BatchResult{}, errors.New("database detail must not become a failure code")
			}
			return platform.BatchResult{Done: true, Inserted: 2}, nil
		},
	}
	cfg := testConfig(2)
	w := newTestWorker(t, repo, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := startRun(ctx, w)
	awaitSignal(t, processed)
	awaitSignal(t, processed)
	waitFor(t, func() bool { return w.Snapshot().Completed == 1 && len(repoFailures(repo)) == 1 })
	cancel()
	if err := awaitRun(t, done); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	_, fails, _ := repo.snapshot()
	if len(fails) != 1 || fails[0].code != "batch_error" || fails[0].backoff != cfg.RetryBackoffCap || fails[0].maxAttempts != cfg.MaxAttempts {
		t.Fatalf("FailFanout calls = %+v", fails)
	}
	snapshot := w.Snapshot()
	if snapshot.Completed != 1 || snapshot.Materialized != 2 {
		t.Fatalf("snapshot = %+v, want one completion and two rows", snapshot)
	}
}

func TestPanicRecordsSafeFailureAndWorkerContinues(t *testing.T) {
	processed := make(chan struct{}, 2)
	repo := &fakeRepository{
		jobs: []platform.FanoutJob{{ID: "panic", Attempts: 1}, {ID: "after-panic", Attempts: 1}},
		process: func(_ context.Context, job platform.FanoutJob, _ int, _ time.Duration) (platform.BatchResult, error) {
			processed <- struct{}{}
			if job.ID == "panic" {
				panic("sensitive panic value")
			}
			return platform.BatchResult{Done: true}, nil
		},
	}
	w := newTestWorker(t, repo, testConfig(1))
	ctx, cancel := context.WithCancel(context.Background())
	done := startRun(ctx, w)
	awaitSignal(t, processed)
	awaitSignal(t, processed)
	waitFor(t, func() bool { return w.Snapshot().Completed == 1 && len(repoFailures(repo)) == 1 })
	cancel()
	if err := awaitRun(t, done); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	_, fails, jobs := repo.snapshot()
	if len(fails) != 1 || fails[0].code != "worker_panic" {
		t.Fatalf("FailFanout calls = %+v, want worker_panic", fails)
	}
	if len(jobs) != 2 || jobs[1] != "after-panic" {
		t.Fatalf("processed jobs = %v, want worker to continue", jobs)
	}
	if w.Snapshot().Completed != 1 {
		t.Fatalf("completed = %d, want 1 after panic recovery", w.Snapshot().Completed)
	}
}

func TestClaimErrorsRetryWithBoundAndThenStop(t *testing.T) {
	repo := &fakeRepository{claimErr: errors.New("database error")}
	cfg := testConfig(1)
	cfg.MaxConsecutivePollErrors = 3
	w := newTestWorker(t, repo, cfg)
	if err := w.Run(context.Background()); err == nil {
		t.Fatal("Run() error = nil, want bounded repository failure")
	}
	claims, _, _ := repo.snapshot()
	if claims != 3 {
		t.Fatalf("claim attempts = %d, want 3", claims)
	}
	if got := w.Snapshot().Errors; got != 3 {
		t.Fatalf("error count = %d, want 3", got)
	}
}

func TestWorkerConfigValidatesLeaseAndBatchTimeout(t *testing.T) {
	cfg := testConfig(1)
	cfg.LeaseDuration = cfg.BatchTimeout
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want lease/timeout guard")
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for worker condition")
}

func repoFailures(repo *fakeRepository) []failCall {
	_, fails, _ := repo.snapshot()
	return fails
}
