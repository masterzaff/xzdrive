package jobs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"xzdrive/internal/backend"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
)

func newRunner(t *testing.T) (*Runner, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := New(st, nil)
	r.Backoff = func(int) time.Duration { return 10 * time.Millisecond }
	return r, st
}

func waitState(t *testing.T, r *Runner, id string, want ...string) View {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		v, err := r.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if v.State == w {
				return v
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	v, _ := r.Get(context.Background(), id)
	t.Fatalf("job %s: state %s, want %v (reason %q)", id, v.State, want, v.Reason)
	return v
}

func TestRetriesThenSucceeds(t *testing.T) {
	r, _ := newRunner(t)
	var calls atomic.Int32
	r.Register("flaky", func(ctx context.Context, run *Run) error {
		if calls.Add(1) < 3 {
			return fmt.Errorf("read: %w", errors.New("connection reset by peer"))
		}
		var p struct{ N int }
		if err := run.Params(&p); err != nil || p.N != 7 {
			return Permanent(fmt.Errorf("params %+v %v", p, err))
		}
		return nil
	})
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	j, err := r.Enqueue(context.Background(), "flaky", map[string]int{"N": 7})
	if err != nil {
		t.Fatal(err)
	}
	v := waitState(t, r, j.ID, store.JobDone)
	if v.Attempts != 3 || v.FinishedAt == nil || v.Error != "" {
		t.Fatalf("done job %+v", v)
	}
}

func TestPermanentAndExhausted(t *testing.T) {
	r, _ := newRunner(t)
	r.MaxAttempts = 2
	r.Register("gone", func(context.Context, *Run) error { return fmt.Errorf("x: %w", backend.ErrNotFound) })
	r.Register("flaky", func(context.Context, *Run) error { return errors.New("HTTP 503") })
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	g, _ := r.Enqueue(ctx, "gone", nil)
	f, _ := r.Enqueue(ctx, "flaky", nil)
	if v := waitState(t, r, g.ID, store.JobFailed); v.Attempts != 1 || v.Reason == "" {
		t.Fatalf("permanent failure should not retry: %+v", v)
	}
	if v := waitState(t, r, f.ID, store.JobFailed); v.Attempts != 2 {
		t.Fatalf("transient failure should use all attempts: %+v", v)
	}
	// Retry starts over with fresh attempts.
	if _, err := r.Retry(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if v := waitState(t, r, f.ID, store.JobFailed); v.Attempts != 2 {
		t.Fatalf("after retry: %+v", v)
	}
	if _, err := r.Enqueue(ctx, "nope", nil); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestLockedWaitsWithoutUsingAttempts(t *testing.T) {
	r, _ := newRunner(t)
	r.Register("locked", func(context.Context, *Run) error { return keys.ErrLocked })
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	j, _ := r.Enqueue(context.Background(), "locked", nil)
	time.Sleep(100 * time.Millisecond)
	v, _ := r.Get(context.Background(), j.ID)
	if v.State != store.JobQueued || v.Attempts != 0 || v.NextRunAt == nil {
		t.Fatalf("locked job %+v", v)
	}
}

func TestCancelAndResume(t *testing.T) {
	r, st := newRunner(t)
	started := make(chan struct{}, 4)
	var seen atomic.Value
	r.Register("long", func(ctx context.Context, run *Run) error {
		seen.Store(run.Done("a"))
		if err := run.MarkDone(ctx, "a"); err != nil {
			return err
		}
		run.SetTotal(2, 10)
		run.Add(1, 5)
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	j, _ := r.Enqueue(context.Background(), "long", nil)
	<-started
	v, _ := r.Get(context.Background(), j.ID)
	if v.State != store.JobRunning || v.Progress.ItemsDone != 1 || v.Progress.Bytes != 10 {
		t.Fatalf("running view %+v", v)
	}
	if err := r.Delete(context.Background(), j.ID); !errors.Is(err, ErrRunning) {
		t.Fatalf("delete while running: %v", err)
	}

	// A shutdown leaves the job queued, without using up an attempt, and
	// the next start resumes it with its done set.
	cancel()
	waitState(t, r, j.ID, store.JobQueued)
	r2 := New(st, nil)
	r2.Register("long", r.kinds["long"])
	if err := r2.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-started
	if seen.Load() != true {
		t.Fatal("the resumed attempt should see its finished piece")
	}
	if v, _ := r2.Get(context.Background(), j.ID); v.Attempts != 1 {
		t.Fatalf("attempts after shutdown + resume: %+v", v)
	}
	if _, err := r2.Cancel(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	v = waitState(t, r2, j.ID, store.JobCanceled)
	if v.Progress.ItemsDone != 1 {
		t.Fatalf("canceled job keeps its progress: %+v", v)
	}
	if err := r2.Clear(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Get(context.Background(), j.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cleared job still there: %v", err)
	}
	if done, _ := st.JobDone(context.Background(), j.ID); len(done) != 0 {
		t.Fatalf("done set outlived its job: %v", done)
	}
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute}
	for i, w := range want {
		if got := Backoff(i + 1); got != w {
			t.Errorf("Backoff(%d) = %v, want %v", i+1, got, w)
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		err  error
		want Class
	}{
		{errors.New("googleapi: Error 403: The user's Drive storage quota has been exceeded., storageQuotaExceeded"), Fail},
		{errors.New("googleapi: Error 403: Rate Limit Exceeded, rateLimitExceeded"), Throttled},
		{fmt.Errorf("put: %w", errors.New("HTTP 429 Too Many Requests")), Throttled},
		{fmt.Errorf("x: %w", backend.ErrExists), Fail},
		{keys.ErrLocked, Waiting},
		{errors.New("unexpected EOF"), Retry},
	}
	for _, c := range cases {
		if got := Classify(c.err); got != c.want {
			t.Errorf("Classify(%q) = %v, want %v", c.err, got, c.want)
		}
		if Explain(c.err) == "" {
			t.Errorf("no reason for %q", c.err)
		}
	}
}

func TestProgressResetsAttempts(t *testing.T) {
	r, _ := newRunner(t)
	r.MaxAttempts = 2
	r.ThrottleWait = 10 * time.Millisecond
	var calls atomic.Int32
	// Six failures in all, but each attempt finishes a piece first, and two
	// are rate limits: a job this long and slow still finishes.
	r.Register("long", func(ctx context.Context, run *Run) error {
		n := calls.Add(1)
		if n == 1 {
			if err := run.Skip(ctx, "file:gone", "/d/gone", "gone"); err != nil {
				return err
			}
		}
		if n > 6 {
			return nil
		}
		if err := run.MarkDone(ctx, fmt.Sprintf("file:%d", n)); err != nil {
			return err
		}
		if n%3 == 0 {
			return errors.New("googleapi: Error 403: User rate limit exceeded., userRateLimitExceeded")
		}
		return errors.New("read: connection reset by peer")
	})
	r.Register("stuck", func(ctx context.Context, run *Run) error {
		return errors.New("read: connection reset by peer")
	})
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	j, err := r.Enqueue(context.Background(), "long", struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	v := waitState(t, r, j.ID, store.JobDone, store.JobFailed)
	if v.State != store.JobDone || calls.Load() != 7 {
		t.Fatalf("long job: %s after %d calls (%s)", v.State, calls.Load(), v.Error)
	}
	if v.Progress.SkippedCount != 1 || len(v.Progress.Skipped) != 1 || v.Progress.Skipped[0] != (Skipped{Path: "/d/gone", Why: "gone"}) {
		t.Fatalf("skipped %+v", v.Progress)
	}
	// Without progress, attempts still run out.
	j, err = r.Enqueue(context.Background(), "stuck", struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if v := waitState(t, r, j.ID, store.JobFailed); v.Attempts != 2 {
		t.Fatalf("stuck job: %+v", v)
	}
}
