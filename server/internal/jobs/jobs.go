// Package jobs runs background work (copies, moves between drives, backups)
// from a queue in the database, retrying failures that are likely to pass.
//
// A job survives restarts: a job that was running when the process stopped
// is queued again and resumes, because each kind records finished pieces
// (Run.MarkDone) and skips them on the next attempt.
//
// Long jobs: MaxAttempts counts failures in a row, so an attempt that
// finished some pieces before failing starts the count over. Rate limits
// and locked encryption wait without using up attempts. Pieces that can
// never be done (a file deleted meanwhile, a damaged file) are skipped
// with Run.Skip and listed, rather than failing the whole job.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"xzdrive/internal/store"
)

var (
	ErrUnknownKind = errors.New("jobs: unknown job kind")
	ErrRunning     = errors.New("jobs: the job is running")
)

// Func does one attempt of a job. It returns nil when the job is finished.
type Func func(ctx context.Context, r *Run) error

// Defaults.
const (
	DefaultWorkers     = 2
	DefaultMaxAttempts = 5
	// KeepFinished is how many done or canceled jobs List keeps showing.
	KeepFinished = 50
	// lockedWait is how long a job waits for encryption to be unlocked.
	lockedWait = time.Minute
	// DefaultThrottleWait is how long a rate-limited job waits. Providers'
	// clients already retry short limits, so one that gets here is a long
	// one (e.g. Google Drive's daily upload limit).
	DefaultThrottleWait = 15 * time.Minute
	// maxSkippedShown caps the skipped pieces listed in a job's progress.
	maxSkippedShown = 50
)

// Backoff is the wait before attempt n+1 after n failures: 1m, 2m, 4m, …
// up to 30m.
func Backoff(n int) time.Duration {
	d := time.Minute
	for i := 1; i < n && d < 30*time.Minute; i++ {
		d *= 2
	}
	return min(d, 30*time.Minute)
}

type Runner struct {
	st    *store.Store
	log   *slog.Logger
	kinds map[string]Func

	// Settable before Start. MaxAttempts can change later with
	// SetMaxAttempts.
	Workers      int
	MaxAttempts  int
	Backoff      func(failures int) time.Duration
	ThrottleWait time.Duration
	// OnFinish, if set, is called after a job leaves the running state.
	OnFinish func(store.Job)

	mu     sync.Mutex
	active map[string]*active
	wake   chan struct{}
	ctx    context.Context
}

type active struct {
	cancel   context.CancelFunc
	canceled bool
	prog     *progress
}

func New(st *store.Store, log *slog.Logger) *Runner {
	if log == nil {
		log = slog.Default()
	}
	return &Runner{
		st:           st,
		log:          log,
		kinds:        map[string]Func{},
		Workers:      DefaultWorkers,
		MaxAttempts:  DefaultMaxAttempts,
		Backoff:      Backoff,
		ThrottleWait: DefaultThrottleWait,
		active:       map[string]*active{},
		wake:         make(chan struct{}, 1),
	}
}

// SetMaxAttempts changes how many attempts new and retried jobs get.
func (r *Runner) SetMaxAttempts(n int) {
	r.mu.Lock()
	r.MaxAttempts = n
	r.mu.Unlock()
}

func (r *Runner) maxAttempts() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.MaxAttempts
}

// Register adds a job kind. Call before Start.
func (r *Runner) Register(kind string, fn Func) { r.kinds[kind] = fn }

func (r *Runner) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Start runs the queue until ctx ends.
func (r *Runner) Start(ctx context.Context) error {
	if err := r.st.RequeueRunning(ctx); err != nil {
		return err
	}
	r.mu.Lock()
	r.ctx = ctx
	r.mu.Unlock()
	go r.loop(ctx)
	return nil
}

func (r *Runner) loop(ctx context.Context) {
	for {
		r.dispatch(ctx)
		wait := time.Hour
		if next, err := r.st.NextJobAt(ctx); err == nil && !next.IsZero() {
			wait = max(time.Until(next), 50*time.Millisecond)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-r.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

func (r *Runner) dispatch(ctx context.Context) {
	due, err := r.st.DueJobs(ctx, time.Now())
	if err != nil {
		if ctx.Err() == nil {
			r.log.Error("jobs: listing due jobs", "err", err)
		}
		return
	}
	for _, j := range due {
		r.mu.Lock()
		busy := len(r.active) >= r.Workers
		_, running := r.active[j.ID]
		r.mu.Unlock()
		if busy {
			return
		}
		if !running {
			r.start(ctx, j)
		}
	}
}

func (r *Runner) start(ctx context.Context, j store.Job) {
	fn, ok := r.kinds[j.Kind]
	now := time.Now()
	if !ok {
		j.State, j.Error, j.Reason, j.FinishedAt, j.UpdatedAt = store.JobFailed, ErrUnknownKind.Error(), "This kind of job isn't supported by this server version.", now, now
		r.save(j)
		return
	}
	done, err := r.st.JobDone(ctx, j.ID)
	if err != nil {
		r.log.Error("jobs: loading progress", "job", j.ID, "err", err)
		return
	}
	j.State, j.Attempts, j.UpdatedAt = store.JobRunning, j.Attempts+1, now
	if err := r.st.UpdateJob(ctx, j); err != nil {
		r.log.Error("jobs: starting", "job", j.ID, "err", err)
		return
	}
	jctx, cancel := context.WithCancel(ctx)
	a := &active{cancel: cancel, prog: newProgress(r.st, j.ID, done)}
	r.mu.Lock()
	r.active[j.ID] = a
	r.mu.Unlock()
	go func() {
		defer cancel()
		err := safeRun(jctx, fn, &Run{Job: j, progress: a.prog})
		r.finish(ctx, j, a, err)
	}()
}

func safeRun(ctx context.Context, fn Func, run *Run) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = Permanent(fmt.Errorf("jobs: panic: %v", p))
		}
	}()
	return fn(ctx, run)
}

func (r *Runner) finish(ctx context.Context, j store.Job, a *active, err error) {
	r.mu.Lock()
	delete(r.active, j.ID)
	canceled := a.canceled
	r.mu.Unlock()
	defer r.poke()

	now := time.Now()
	j.UpdatedAt = now
	j.Progress = a.prog.json()
	switch {
	case canceled:
		j.State, j.FinishedAt = store.JobCanceled, now
	case err == nil:
		j.State, j.FinishedAt, j.Error, j.Reason = store.JobDone, now, "", ""
	case ctx.Err() != nil:
		// Shutting down: try again on the next start, without counting this.
		j.State, j.Attempts, j.NextRunAt = store.JobQueued, j.Attempts-1, now
	default:
		j.Error, j.Reason = err.Error(), Explain(err)
		switch Classify(err) {
		case Waiting:
			j.State, j.Attempts, j.NextRunAt = store.JobQueued, j.Attempts-1, now.Add(lockedWait)
		case Throttled:
			j.State, j.Attempts, j.NextRunAt = store.JobQueued, j.Attempts-1, now.Add(r.ThrottleWait)
		case Retry:
			if a.prog.progressed() {
				// It got somewhere: count failures afresh from this one.
				j.Attempts = 1
			}
			if j.Attempts < j.MaxAttempts {
				j.State, j.NextRunAt = store.JobQueued, now.Add(r.Backoff(j.Attempts))
			} else {
				j.State, j.FinishedAt = store.JobFailed, now
			}
		default:
			j.State, j.FinishedAt = store.JobFailed, now
		}
		r.log.Warn("jobs: attempt failed", "job", j.ID, "kind", j.Kind, "attempt", j.Attempts, "state", j.State, "err", err)
	}
	r.save(j)
	if r.OnFinish != nil && j.State != store.JobQueued {
		r.OnFinish(j)
	}
}

func (r *Runner) save(j store.Job) {
	if err := r.st.UpdateJob(context.Background(), j); err != nil {
		r.log.Error("jobs: saving", "job", j.ID, "err", err)
	}
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Enqueue adds a job; params are stored as JSON and handed to the kind.
func (r *Runner) Enqueue(ctx context.Context, kind string, params any) (View, error) {
	if _, ok := r.kinds[kind]; !ok {
		return View{}, ErrUnknownKind
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return View{}, err
	}
	now := time.Now()
	j := store.Job{
		ID: newID(), Kind: kind, Params: string(raw), State: store.JobQueued, MaxAttempts: r.maxAttempts(),
		NextRunAt: now, Progress: "{}", Checkpoint: "{}", CreatedAt: now, UpdatedAt: now,
	}
	if err := r.st.InsertJob(ctx, j); err != nil {
		return View{}, err
	}
	r.poke()
	return r.view(j), nil
}

// List returns current and failed jobs and the latest finished ones.
func (r *Runner) List(ctx context.Context) ([]View, error) {
	js, err := r.st.ListJobs(ctx, KeepFinished)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(js))
	for i, j := range js {
		out[i] = r.view(j)
	}
	return out, nil
}

func (r *Runner) Get(ctx context.Context, id string) (View, error) {
	j, err := r.st.GetJob(ctx, id)
	if err != nil {
		return View{}, err
	}
	return r.view(j), nil
}

// Cancel stops a running job or drops a queued or failed one. Pieces it
// already finished stay finished (a canceled move leaves the files it moved
// at the destination).
func (r *Runner) Cancel(ctx context.Context, id string) (View, error) {
	r.mu.Lock()
	if a, ok := r.active[id]; ok {
		a.canceled = true
		a.cancel()
		r.mu.Unlock()
		return r.Get(ctx, id)
	}
	r.mu.Unlock()
	j, err := r.st.GetJob(ctx, id)
	if err != nil {
		return View{}, err
	}
	if j.State == store.JobQueued || j.State == store.JobFailed {
		now := time.Now()
		j.State, j.FinishedAt, j.UpdatedAt = store.JobCanceled, now, now
		if err := r.st.UpdateJob(ctx, j); err != nil {
			return View{}, err
		}
	}
	return r.view(j), nil
}

// Retry queues a failed or canceled job again, with fresh attempts. It
// resumes after the pieces already done.
func (r *Runner) Retry(ctx context.Context, id string) (View, error) {
	j, err := r.st.GetJob(ctx, id)
	if err != nil {
		return View{}, err
	}
	if j.State == store.JobFailed || j.State == store.JobCanceled {
		now := time.Now()
		j.State, j.Attempts, j.NextRunAt, j.FinishedAt, j.UpdatedAt = store.JobQueued, 0, now, time.Time{}, now
		j.MaxAttempts = r.maxAttempts()
		j.Error, j.Reason = "", ""
		if err := r.st.UpdateJob(ctx, j); err != nil {
			return View{}, err
		}
		r.poke()
	} else if j.State == store.JobQueued {
		// Waiting out a backoff: start now.
		j.NextRunAt, j.UpdatedAt = time.Now(), time.Now()
		if err := r.st.UpdateJob(ctx, j); err != nil {
			return View{}, err
		}
		r.poke()
	}
	return r.view(j), nil
}

// Delete removes a job that isn't running.
func (r *Runner) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	_, running := r.active[id]
	r.mu.Unlock()
	if running {
		return ErrRunning
	}
	if _, err := r.st.GetJob(ctx, id); err != nil {
		return err
	}
	return r.st.DeleteJob(ctx, id)
}

// Clear removes finished (done and canceled) jobs.
func (r *Runner) Clear(ctx context.Context) error {
	_, err := r.st.DeleteFinishedJobs(ctx)
	return err
}

// Run is one attempt of a job, handed to its Func. It implements
// vfs.Progress.
type Run struct {
	Job store.Job
	*progress
}

// Params decodes the job's parameters.
func (r *Run) Params(v any) error { return json.Unmarshal([]byte(r.Job.Params), v) }

// --- progress ---

type progress struct {
	st    *store.Store
	jobID string

	mu        sync.Mutex
	items     int
	itemsDone int
	bytes     int64
	bytesDone int64
	current   string
	curSize   int64 // stored size of the current file
	curDone   int64 // bytes of it handled so far
	done      map[string]bool
	marked    int // pieces finished or skipped in this attempt
	skipped   []Skipped
}

// skipPrefix marks skipped pieces among a job's done keys:
// "skip:<why>:<path>".
const skipPrefix = "skip:"

func newProgress(st *store.Store, jobID string, done map[string]bool) *progress {
	p := &progress{st: st, jobID: jobID, done: done}
	for k := range done {
		if rest, ok := strings.CutPrefix(k, skipPrefix); ok {
			why, path, _ := strings.Cut(rest, ":")
			p.skipped = append(p.skipped, Skipped{Path: path, Why: why})
		}
	}
	slices.SortFunc(p.skipped, func(a, b Skipped) int { return strings.Compare(a.Path, b.Path) })
	return p
}

func (p *progress) progressed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.marked > 0
}

func (p *progress) SetTotal(items int, bytes int64) {
	p.mu.Lock()
	p.items, p.bytes, p.itemsDone, p.bytesDone = items, bytes, 0, 0
	p.mu.Unlock()
}

func (p *progress) Add(items int, bytes int64) {
	p.mu.Lock()
	p.itemsDone += items
	p.bytesDone += bytes
	if items == 0 && p.current != "" {
		p.curDone = max(0, p.curDone+bytes)
	}
	p.mu.Unlock()
}

func (p *progress) SetCurrent(s string, size int64) {
	p.mu.Lock()
	p.current, p.curSize, p.curDone = s, size, 0
	p.mu.Unlock()
}

func (p *progress) Done(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done[key]
}

func (p *progress) MarkDone(ctx context.Context, key string) error {
	// Recorded even if the job is being canceled: the piece did finish.
	if err := p.st.AddJobDone(context.WithoutCancel(ctx), p.jobID, key); err != nil {
		return err
	}
	p.mu.Lock()
	p.done[key] = true
	p.marked++
	p.mu.Unlock()
	return nil
}

// Skip gives up on one piece for good (why: "gone" or "damaged"): it is
// marked done under key and listed with the job, which carries on.
func (p *progress) Skip(ctx context.Context, key, path, why string) error {
	if err := p.st.AddJobDone(context.WithoutCancel(ctx), p.jobID, skipPrefix+why+":"+path); err != nil {
		return err
	}
	p.mu.Lock()
	p.skipped = append(p.skipped, Skipped{Path: path, Why: why})
	p.mu.Unlock()
	return p.MarkDone(ctx, key)
}

// Skipped is a piece a job gave up on.
type Skipped struct {
	Path string `json:"path"`
	// Why: "gone" (deleted or moved before its turn) or "damaged" (it
	// can't be read).
	Why string `json:"why"`
}

// Progress is a snapshot of how far a job got.
type Progress struct {
	Items     int    `json:"items"`
	ItemsDone int    `json:"itemsDone"`
	Bytes     int64  `json:"bytes"`
	BytesDone int64  `json:"bytesDone"`
	Current   string `json:"current,omitempty"`
	// CurrentBytes and CurrentDone are the current file's size and how much
	// of it is done.
	CurrentBytes int64 `json:"currentBytes,omitempty"`
	CurrentDone  int64 `json:"currentDone,omitempty"`
	// Skipped lists the first pieces given up on; SkippedCount counts all.
	Skipped      []Skipped `json:"skipped,omitempty"`
	SkippedCount int       `json:"skippedCount,omitempty"`
}

func (p *progress) snapshot() Progress {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Progress{Items: p.items, ItemsDone: p.itemsDone, Bytes: p.bytes, BytesDone: p.bytesDone, Current: p.current,
		CurrentBytes: p.curSize, CurrentDone: min(p.curDone, p.curSize),
		Skipped: slices.Clone(p.skipped[:min(len(p.skipped), maxSkippedShown)]), SkippedCount: len(p.skipped)}
}

func (p *progress) json() string {
	s := p.snapshot()
	s.Current, s.CurrentBytes, s.CurrentDone = "", 0, 0
	raw, _ := json.Marshal(s)
	return string(raw)
}

// --- views ---

// View is a job as the API shows it.
type View struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	State       string          `json:"state"`
	Params      json.RawMessage `json:"params"`
	Attempts    int             `json:"attempts"`
	MaxAttempts int             `json:"maxAttempts"`
	// NextRunAt is set while a queued job waits (e.g. before a retry).
	NextRunAt  *time.Time `json:"nextRunAt,omitempty"`
	Error      string     `json:"error,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	Progress   Progress   `json:"progress"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

func (r *Runner) view(j store.Job) View {
	v := View{
		ID: j.ID, Kind: j.Kind, State: j.State, Params: json.RawMessage(j.Params), Attempts: j.Attempts,
		MaxAttempts: j.MaxAttempts, Error: j.Error, Reason: j.Reason, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
	}
	_ = json.Unmarshal([]byte(j.Progress), &v.Progress)
	r.mu.Lock()
	if a, ok := r.active[j.ID]; ok {
		v.State = store.JobRunning
		v.Progress = a.prog.snapshot()
	}
	r.mu.Unlock()
	if v.State == store.JobQueued && time.Until(j.NextRunAt) > 0 {
		t := j.NextRunAt
		v.NextRunAt = &t
	}
	if !j.FinishedAt.IsZero() {
		t := j.FinishedAt
		v.FinishedAt = &t
	}
	return v
}
