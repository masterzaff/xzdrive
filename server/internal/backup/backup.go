package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"xzdrive/internal/jobs"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/vfs"
)

const (
	metaSettings = "backup.settings"
	metaStatus   = "backup.status"

	// ServerTarget names the folder on the server in settings and status.
	ServerTarget = "server"
)

var nameRE = regexp.MustCompile(`^xzdrive-\d{8}T\d{6}Z\.backup\.xzd$`)

// FileName is the name of a backup made at t.
func FileName(t time.Time) string {
	return "xzdrive-" + t.UTC().Format("20060102T150405Z") + ".backup.xzd"
}

// Schedules.
const (
	ScheduleInterval = "interval" // every EveryHours hours
	ScheduleDaily    = "daily"    // once a day at DailyAt in TimeZone
)

// Settings say where and how often to back up.
type Settings struct {
	Enabled    bool   `json:"enabled"`
	Schedule   string `json:"schedule"`
	EveryHours int    `json:"everyHours"`
	// DailyAt is "HH:MM" in TimeZone (an IANA name such as "Asia/Jakarta";
	// empty: the server's own time zone).
	DailyAt  string `json:"dailyAt"`
	TimeZone string `json:"timeZone"`
	Keep     int    `json:"keep"`
	// Server writes backups to the server's backup folder.
	Server bool `json:"server"`
	// Drives are folders on drives, e.g. "/gdrive/backups/xzdrive".
	Drives []string `json:"drives"`
}

// DefaultSettings: daily to the server's folder, keeping 14.
var DefaultSettings = Settings{
	Enabled: true, Schedule: ScheduleInterval, EveryHours: 24, DailyAt: "03:00", Keep: 14, Server: true, Drives: []string{},
}

// Validate checks ranges and tidies drive paths.
func (s *Settings) Validate() error {
	if s.Schedule == "" {
		s.Schedule = ScheduleInterval
	}
	if s.Schedule != ScheduleInterval && s.Schedule != ScheduleDaily {
		return fmt.Errorf("unknown schedule %q", s.Schedule)
	}
	if s.EveryHours < 1 || s.EveryHours > 24*7 {
		return errors.New("backups can run every 1 to 168 hours")
	}
	if s.DailyAt == "" {
		s.DailyAt = DefaultSettings.DailyAt
	}
	if _, _, err := parseClock(s.DailyAt); err != nil {
		return err
	}
	if _, err := time.LoadLocation(s.TimeZone); err != nil {
		return fmt.Errorf("unknown time zone %q", s.TimeZone)
	}
	if s.Keep < 1 || s.Keep > 100 {
		return errors.New("keep 1 to 100 backups")
	}
	if len(s.Drives) > 10 {
		return errors.New("at most 10 drive folders")
	}
	out := []string{}
	for _, d := range s.Drives {
		d = path.Clean("/" + strings.TrimSpace(d))
		if strings.Count(d, "/") < 1 || d == "/" {
			return fmt.Errorf("%q isn't a folder on a drive", d)
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	s.Drives = out
	return nil
}

// parseClock reads "HH:MM".
func parseClock(v string) (h, m int, err error) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return 0, 0, fmt.Errorf("the time must look like 03:00, not %q", v)
	}
	return t.Hour(), t.Minute(), nil
}

// lastSlot is the latest daily time at or before now.
func (s Settings) lastSlot(now time.Time) time.Time {
	loc, err := time.LoadLocation(s.TimeZone)
	if err != nil {
		loc = time.Local
	}
	h, m, _ := parseClock(s.DailyAt)
	n := now.In(loc)
	t := time.Date(n.Year(), n.Month(), n.Day(), h, m, 0, 0, loc)
	if t.After(now) {
		t = time.Date(n.Year(), n.Month(), n.Day()-1, h, m, 0, 0, loc)
	}
	return t
}

// NextAt is when the schedule next calls for a backup, given the last one
// started at queued; a time not after now means one is due. A daily
// backup missed (the server was off, or locked) runs as soon as it can.
func (s Settings) NextAt(queued, now time.Time) time.Time {
	if s.Schedule != ScheduleDaily {
		return queued.Add(time.Duration(s.EveryHours) * time.Hour)
	}
	last := s.lastSlot(now)
	if queued.Before(last) {
		return last
	}
	return time.Date(last.Year(), last.Month(), last.Day()+1, last.Hour(), last.Minute(), 0, 0, last.Location())
}

func (s Settings) targets() []string {
	var ts []string
	if s.Server {
		ts = append(ts, ServerTarget)
	}
	return append(ts, s.Drives...)
}

// TargetStatus is the latest outcome at one target.
type TargetStatus struct {
	OKAt    time.Time `json:"okAt,omitzero"`
	File    string    `json:"file,omitempty"`
	Size    int64     `json:"size,omitempty"`
	Error   string    `json:"error,omitempty"`
	ErrorAt time.Time `json:"errorAt,omitzero"`
}

// Status records recent runs.
type Status struct {
	// QueuedAt is when the last backup was started (by schedule or by hand).
	QueuedAt time.Time               `json:"queuedAt,omitzero"`
	Targets  map[string]TargetStatus `json:"targets"`
}

// Service makes backups.
type Service struct {
	st        *store.Store
	keys      *keys.Manager
	vfs       *vfs.VFS
	serverDir string
	tmpDir    string
	version   string

	mu sync.Mutex // status updates
}

// New returns a Service writing server-side backups to serverDir and
// working files to tmpDir.
func New(st *store.Store, km *keys.Manager, v *vfs.VFS, serverDir, tmpDir, version string) *Service {
	return &Service{st: st, keys: km, vfs: v, serverDir: serverDir, tmpDir: tmpDir, version: version}
}

// ServerDir is where server-side backups go.
func (s *Service) ServerDir() string { return s.serverDir }

func (s *Service) Settings(ctx context.Context) (Settings, error) {
	raw, err := s.st.GetMeta(ctx, metaSettings)
	if errors.Is(err, store.ErrNotFound) {
		d := DefaultSettings
		d.Drives = []string{}
		return d, nil
	}
	if err != nil {
		return Settings{}, err
	}
	set := DefaultSettings
	if err := json.Unmarshal(raw, &set); err != nil {
		return Settings{}, err
	}
	if set.Drives == nil {
		set.Drives = []string{}
	}
	return set, nil
}

func (s *Service) SetSettings(ctx context.Context, set Settings) (Settings, error) {
	if err := set.Validate(); err != nil {
		return Settings{}, err
	}
	raw, _ := json.Marshal(set)
	return set, s.st.SetMeta(ctx, metaSettings, raw)
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	st := Status{Targets: map[string]TargetStatus{}}
	raw, err := s.st.GetMeta(ctx, metaStatus)
	if errors.Is(err, store.ErrNotFound) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return Status{Targets: map[string]TargetStatus{}}, nil
	}
	if st.Targets == nil {
		st.Targets = map[string]TargetStatus{}
	}
	return st, nil
}

func (s *Service) updateStatus(ctx context.Context, fn func(*Status)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.Status(ctx)
	if err != nil {
		return err
	}
	fn(&st)
	raw, _ := json.Marshal(st)
	return s.st.SetMeta(context.WithoutCancel(ctx), metaStatus, raw)
}

// MarkQueued records that a backup was just started.
func (s *Service) MarkQueued(ctx context.Context) error {
	return s.updateStatus(ctx, func(st *Status) { st.QueuedAt = time.Now() })
}

// Due reports whether the schedule calls for a backup now. Backups need
// encryption unlocked, so none is due while it's locked.
func (s *Service) Due(ctx context.Context) (bool, error) {
	set, err := s.Settings(ctx)
	if err != nil || !set.Enabled || len(set.targets()) == 0 {
		return false, err
	}
	if state, err := s.keys.State(ctx); err != nil || state != keys.StateUnlocked {
		return false, err
	}
	st, err := s.Status(ctx)
	if err != nil {
		return false, err
	}
	now := time.Now()
	return !set.NextAt(st.QueuedAt, now).After(now), nil
}

// Run makes one backup and writes it to every target, pruning old ones.
// Targets finished in an earlier attempt of the same job are skipped.
func (s *Service) Run(ctx context.Context, prog vfs.Progress) error {
	kek, err := s.keys.KEK()
	if err != nil {
		return err
	}
	kit, err := s.keys.RecoveryKit(ctx)
	if err != nil {
		return err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	var todo []string
	for _, t := range set.targets() {
		if !prog.Done("target:" + t) {
			todo = append(todo, t)
		}
	}
	if len(set.targets()) == 0 {
		return jobs.Permanent(errors.New("no backup destinations are set"))
	}
	if len(todo) == 0 {
		return nil
	}

	if err := os.MkdirAll(s.tmpDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(s.tmpDir, "backup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	now := time.Now().UTC().Truncate(time.Second)
	name := FileName(now)
	dbPath := filepath.Join(tmp, FileDB)
	if err := s.st.Snapshot(ctx, dbPath, vfs.IndexMetaPrefix, keys.MetaKeyFile); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(tmp, name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	m := Manifest{CreatedAt: now, AppVersion: s.version}
	if err := write(f, kek, kit, m, dbPath, s.keys.ServerKey()); err != nil {
		return fmt.Errorf("backup: writing the archive: %w", err)
	}
	size, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}

	prog.SetTotal(len(todo), size*int64(len(todo)))
	var errs []error
	for _, t := range todo {
		prog.SetCurrent(displayTarget(t), size)
		tg := s.target(t)
		err := tg.put(ctx, name, f, size)
		if err == nil {
			err = prune(ctx, tg, set.Keep)
		}
		_ = s.updateStatus(ctx, func(st *Status) {
			ts := st.Targets[t]
			if err != nil {
				ts.Error, ts.ErrorAt = err.Error(), time.Now()
			} else {
				ts = TargetStatus{OKAt: time.Now(), File: name, Size: size}
			}
			st.Targets[t] = ts
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", displayTarget(t), err))
			continue
		}
		prog.Add(1, size)
		if err := prog.MarkDone(ctx, "target:"+t); err != nil {
			return err
		}
	}
	prog.SetCurrent("", 0)
	return errors.Join(errs...)
}

func displayTarget(t string) string {
	if t == ServerTarget {
		return "Server folder"
	}
	return t
}

// prune deletes all but the newest keep backups at tg. Only files named
// like backups are touched.
func prune(ctx context.Context, tg target, keep int) error {
	names, err := tg.list(ctx)
	if err != nil {
		return err
	}
	var bs []string
	for _, n := range names {
		if nameRE.MatchString(n) {
			bs = append(bs, n)
		}
	}
	slices.Sort(bs)
	if len(bs) <= keep {
		return nil
	}
	var errs []error
	for _, n := range bs[:len(bs)-keep] {
		errs = append(errs, tg.remove(ctx, n))
	}
	return errors.Join(errs...)
}

// Verified is the outcome of Verify.
type Verified struct {
	OK         bool      `json:"ok"`
	Error      string    `json:"error,omitempty"`
	Target     string    `json:"target"`
	File       string    `json:"file"`
	CreatedAt  time.Time `json:"createdAt,omitzero"`
	AppVersion string    `json:"appVersion,omitempty"`
	// SameServerKey is false if the backup's server secret differs from
	// this server's (e.g. it came from another install).
	SameServerKey bool `json:"sameServerKey"`
}

// ErrNoBackups means a target holds no backups yet.
var ErrNoBackups = errors.New("backup: no backups there yet")

// Verify reads the newest backup at target back, decrypts it and checks
// the database inside.
func (s *Service) Verify(ctx context.Context, t string) (Verified, error) {
	out := Verified{Target: t}
	kek, err := s.keys.KEK()
	if err != nil {
		return out, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return out, err
	}
	if !slices.Contains(set.targets(), t) {
		return out, fmt.Errorf("%w: backup destination %q", vfs.ErrNotFound, t)
	}
	tg := s.target(t)
	names, err := tg.list(ctx)
	if err != nil {
		return out, err
	}
	names = slices.DeleteFunc(names, func(n string) bool { return !nameRE.MatchString(n) })
	if len(names) == 0 {
		return out, ErrNoBackups
	}
	slices.Sort(names)
	out.File = names[len(names)-1]
	rc, err := tg.open(ctx, out.File)
	if err != nil {
		return out, err
	}
	defer rc.Close()
	if _, err := ReadKit(rc); err != nil {
		return out, err
	}
	if err := os.MkdirAll(s.tmpDir, 0o700); err != nil {
		return out, err
	}
	tmp, err := os.MkdirTemp(s.tmpDir, "verify-*")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(tmp)
	m, err := Extract(rc, kek, tmp)
	if err != nil {
		return out, err
	}
	out.CreatedAt, out.AppVersion = m.CreatedAt, m.AppVersion
	if err := store.IntegrityCheck(ctx, filepath.Join(tmp, FileDB)); err != nil {
		return out, err
	}
	key, err := os.ReadFile(filepath.Join(tmp, FileKey))
	if err != nil {
		return out, err
	}
	out.SameServerKey = string(key) == string(s.keys.ServerKey())
	return out, nil
}
