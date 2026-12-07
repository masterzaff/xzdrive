package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"xzdrive/internal/backup"
	"xzdrive/internal/jobs"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/vfs"
)

const (
	jobBackup = "backup"

	metaMaxAttempts = "jobs.maxAttempts"
	maxMaxAttempts  = 20
)

// Settings is the Settings page: backups and job retries.
type Settings struct {
	Backup backup.Settings `json:"backup"`
	Jobs   JobSettings     `json:"jobs"`
}

type JobSettings struct {
	MaxAttempts int `json:"maxAttempts"`
}

func (s *Server) startBackups(ctx context.Context) error {
	dir := s.cfg.BackupDir
	if dir == "" {
		dir = filepath.Join(filepath.Dir(s.cfg.StagingDir), "backups")
	}
	s.backups = backup.New(s.st, s.keys, s.vfs, dir, filepath.Join(s.cfg.StagingDir, "backup"), s.cfg.Version)
	s.jobs.Register(jobBackup, func(ctx context.Context, r *jobs.Run) error {
		return s.backups.Run(ctx, r)
	})
	if n, err := s.maxAttempts(ctx); err == nil {
		s.jobs.SetMaxAttempts(n)
	}
	go s.backupSchedule(ctx)
	return nil
}

// backupSchedule starts scheduled backups, checking once a minute.
func (s *Server) backupSchedule(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if due, err := s.backups.Due(ctx); err != nil || !due {
			continue
		}
		if _, err := s.startBackup(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("starting a scheduled backup", "err", err)
		}
	}
}

// startBackup queues a backup, or returns the one already queued or running.
func (s *Server) startBackup(ctx context.Context) (jobs.View, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	js, err := s.jobs.List(ctx)
	if err != nil {
		return jobs.View{}, err
	}
	for _, j := range js {
		if j.Kind == jobBackup && (j.State == store.JobQueued || j.State == store.JobRunning) {
			return j, nil
		}
	}
	if err := s.backups.MarkQueued(ctx); err != nil {
		return jobs.View{}, err
	}
	return s.jobs.Enqueue(ctx, jobBackup, struct{}{})
}

func (s *Server) maxAttempts(ctx context.Context) (int, error) {
	raw, err := s.st.GetMeta(ctx, metaMaxAttempts)
	if errors.Is(err, store.ErrNotFound) {
		return jobs.DefaultMaxAttempts, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 1 || n > maxMaxAttempts {
		return jobs.DefaultMaxAttempts, nil
	}
	return n, nil
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	b, err := s.backups.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	n, err := s.maxAttempts(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, Settings{Backup: b, Jobs: JobSettings{MaxAttempts: n}})
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var req Settings
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Jobs.MaxAttempts < 1 || req.Jobs.MaxAttempts > maxMaxAttempts {
		s.fail(w, r, badRequest("attempts must be 1 to %d", maxMaxAttempts))
		return
	}
	if err := req.Backup.Validate(); err != nil {
		s.fail(w, r, badRequest("%s", err.Error()))
		return
	}
	for _, d := range req.Backup.Drives {
		if !s.vfs.OnMount(d) {
			s.fail(w, r, badRequest("%s isn't on a connected drive", d))
			return
		}
	}
	b, err := s.backups.SetSettings(r.Context(), req.Backup)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.SetMeta(r.Context(), metaMaxAttempts, []byte(strconv.Itoa(req.Jobs.MaxAttempts))); err != nil {
		s.fail(w, r, err)
		return
	}
	s.jobs.SetMaxAttempts(req.Jobs.MaxAttempts)
	writeJSON(w, http.StatusOK, Settings{Backup: b, Jobs: req.Jobs})
}

func (s *Server) getBackupStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.backups.Status(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set, err := s.backups.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var next *time.Time
	if set.Enabled {
		t := st.QueuedAt.Add(time.Duration(set.EveryHours) * time.Hour)
		if t.Before(time.Now()) {
			t = time.Now()
		}
		next = &t
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"serverDir": s.backups.ServerDir(),
		"queuedAt":  st.QueuedAt,
		"nextAt":    next,
		"targets":   st.Targets,
	})
}

func (s *Server) runBackup(w http.ResponseWriter, r *http.Request) {
	j, err := s.startBackup(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, j)
}

func (s *Server) verifyBackup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target string `json:"target"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := s.backups.Verify(r.Context(), req.Target)
	switch {
	case errors.Is(err, backup.ErrNoBackups):
		s.fail(w, r, badRequest("there are no backups there yet"))
	case errors.Is(err, keys.ErrLocked), errors.Is(err, vfs.ErrNotFound) && v.File == "":
		s.fail(w, r, err)
	case err != nil:
		// The backup itself is unreadable or damaged: that is the answer.
		v.Error = err.Error()
		writeJSON(w, http.StatusOK, v)
	default:
		v.OK = true
		writeJSON(w, http.StatusOK, v)
	}
}

// maxRestoreSize caps an uploaded backup (they hold only the database).
const maxRestoreSize = 512 << 20

// restoreSetup sets up a fresh server from a backup file (multipart:
// setupToken, passphrase, optional recoveryKit and autoUnlock, file).
func (s *Server) restoreSetup(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRestoreSize)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		s.fail(w, r, badRequest("send the backup as multipart/form-data: %v", err))
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, _, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, badRequest("choose a backup file"))
		return
	}
	defer f.Close()
	pass := []byte(r.FormValue("passphrase"))
	var m backup.Manifest
	err = s.limited(r, func() error {
		s.setupMu.Lock()
		defer s.setupMu.Unlock()
		ctx := r.Context()
		if done, err := s.isSetUp(ctx); err != nil {
			return err
		} else if done || len(s.vfs.Mounts()) > 0 {
			return errAlreadySetUp
		}
		if s.cfg.SetupToken == "" || subtle.ConstantTimeCompare([]byte(r.FormValue("setupToken")), []byte(s.cfg.SetupToken)) != 1 {
			return errForbidden
		}
		u, err := backup.Unpack(ctx, f, pass, r.FormValue("recoveryKit"), s.cfg.StagingDir)
		if errors.Is(err, backup.ErrNotBackup) {
			return badRequest("that isn't an xzdrive backup file")
		}
		if err != nil {
			return err
		}
		defer u.Cleanup()
		m = u.Manifest
		key, err := os.ReadFile(u.KeyPath)
		if err != nil {
			return err
		}
		// The server secret first: nothing on a fresh server depends on it,
		// and the database import after it is all or nothing.
		if err := s.keys.ReplaceServerKey(key); err != nil {
			return err
		}
		if err := s.st.Import(ctx, u.DBPath); err != nil {
			return err
		}
		if err := s.keys.Unlock(ctx, pass); err != nil {
			return err
		}
		if r.FormValue("autoUnlock") != "false" {
			if err := s.keys.SetAutoUnlock(ctx, true); err != nil {
				return err
			}
		}
		if err := s.vfs.LoadRestored(ctx); err != nil {
			return err
		}
		s.log.Info("restored from a backup", "made", m.CreatedAt, "version", m.AppVersion)
		return s.startSession(ctx, w)
	})
	clear(pass)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"createdAt": m.CreatedAt, "mounts": len(s.vfs.Mounts())})
}
