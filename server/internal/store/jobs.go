package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Job states.
const (
	JobQueued   = "queued"
	JobRunning  = "running"
	JobDone     = "done"
	JobFailed   = "failed"
	JobCanceled = "canceled"
)

type Job struct {
	ID          string
	Kind        string
	Params      string
	State       string
	Attempts    int
	MaxAttempts int
	NextRunAt   time.Time
	Error       string
	Reason      string
	Progress    string
	Checkpoint  string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	FinishedAt  time.Time // zero while unfinished
}

const jobCols = `id, kind, params, state, attempts, max_attempts, next_run_at, error, reason, progress, checkpoint, created_at, updated_at, finished_at`

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMs(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

func scanJob(sc interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var next, created, updated, finished int64
	err := sc.Scan(&j.ID, &j.Kind, &j.Params, &j.State, &j.Attempts, &j.MaxAttempts, &next, &j.Error, &j.Reason,
		&j.Progress, &j.Checkpoint, &created, &updated, &finished)
	j.NextRunAt, j.CreatedAt, j.UpdatedAt, j.FinishedAt = fromMs(next), fromMs(created), fromMs(updated), fromMs(finished)
	return j, err
}

func (s *Store) InsertJob(ctx context.Context, j Job) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO jobs (`+jobCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.Kind, j.Params, j.State, j.Attempts, j.MaxAttempts, ms(j.NextRunAt), j.Error, j.Reason, j.Progress,
		j.Checkpoint, ms(j.CreatedAt), ms(j.UpdatedAt), ms(j.FinishedAt))
	return err
}

// UpdateJob saves every field but ID, Kind, Params and CreatedAt.
func (s *Store) UpdateJob(ctx context.Context, j Job) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET state = ?, attempts = ?, max_attempts = ?, next_run_at = ?, error = ?, reason = ?, progress = ?,
		 checkpoint = ?, updated_at = ?, finished_at = ? WHERE id = ?`,
		j.State, j.Attempts, j.MaxAttempts, ms(j.NextRunAt), j.Error, j.Reason, j.Progress, j.Checkpoint,
		ms(j.UpdatedAt), ms(j.FinishedAt), j.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetJob(ctx context.Context, id string) (Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

func (s *Store) queryJobs(ctx context.Context, q string, args ...any) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobCols+` FROM jobs `+q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// ListJobs returns unfinished and failed jobs, plus the latest finished
// (done or canceled) ones up to keepFinished, newest first.
func (s *Store) ListJobs(ctx context.Context, keepFinished int) ([]Job, error) {
	return s.queryJobs(ctx, `WHERE state IN ('queued', 'running', 'failed')
		OR id IN (SELECT id FROM jobs WHERE state IN ('done', 'canceled') ORDER BY finished_at DESC LIMIT ?)
		ORDER BY created_at DESC`, keepFinished)
}

// DueJobs returns queued jobs whose time has come, oldest first.
func (s *Store) DueJobs(ctx context.Context, now time.Time) ([]Job, error) {
	return s.queryJobs(ctx, `WHERE state = 'queued' AND next_run_at <= ? ORDER BY created_at`, now.UnixMilli())
}

// NextJobAt returns when the earliest queued job becomes due (zero: none).
func (s *Store) NextJobAt(ctx context.Context) (time.Time, error) {
	var v sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MIN(next_run_at) FROM jobs WHERE state = 'queued'`).Scan(&v)
	if err != nil || !v.Valid {
		return time.Time{}, err
	}
	return fromMs(v.Int64), nil
}

// RequeueRunning puts jobs left running by a previous process back in the
// queue (they resume from their done set).
func (s *Store) RequeueRunning(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = 'queued', next_run_at = ? WHERE state = 'running'`, time.Now().UnixMilli())
	return err
}

func (s *Store) DeleteJob(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id = ?`, id)
	return err
}

// DeleteFinishedJobs removes done and canceled jobs.
func (s *Store) DeleteFinishedJobs(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE state IN ('done', 'canceled')`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) AddJobDone(ctx context.Context, jobID, key string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO job_done (job_id, key) VALUES (?, ?)`, jobID, key)
	return err
}

func (s *Store) JobDone(ctx context.Context, jobID string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM job_done WHERE job_id = ?`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

func (s *Store) ClearJobDone(ctx context.Context, jobID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM job_done WHERE job_id = ?`, jobID)
	return err
}
