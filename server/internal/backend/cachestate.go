package backend

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Saved listings: a gzipped JSON file per mount, so the first visit after a
// restart doesn't wait on the provider. It holds only names, sizes, times
// and versions, as the search index does.

const stateVersion = 1

type savedState struct {
	Version int                  `json:"version"`
	Key     string               `json:"key"`
	Dirs    map[string]savedDir `json:"dirs"`
}

type savedDir struct {
	Fetched time.Time `json:"fetched"`
	Entries []Entry   `json:"entries"`
}

// load reads saved listings, marking them stale. A missing, unreadable or
// mismatched file just means starting empty.
func (c *Cached) load() {
	f, err := os.Open(c.opt.StateFile)
	if err != nil {
		return
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return
	}
	var st savedState
	if json.NewDecoder(zr).Decode(&st) != nil || st.Version != stateVersion || st.Key != c.opt.StateKey {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for dir, d := range st.Dirs {
		if time.Since(d.Fetched) >= maxStale || len(c.dirs) >= maxCachedDirs {
			continue
		}
		c.dirs[dir] = &cachedDir{entries: d.Entries, fetched: d.Fetched, stale: true}
	}
	c.savedEpoch, c.savedGen = c.epoch, c.gen
}

func (c *Cached) saveLoop(ctx context.Context) {
	t := time.NewTicker(saveEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = c.save()
		}
	}
}

// save writes the listings if they changed since the last save, replacing
// the file atomically.
func (c *Cached) save() error {
	if c.opt.StateFile == "" {
		return nil
	}
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	if c.closed {
		return nil
	}
	c.mu.Lock()
	if c.epoch == c.savedEpoch && c.gen == c.savedGen {
		c.mu.Unlock()
		return nil
	}
	epoch, gen := c.epoch, c.gen
	st := savedState{Version: stateVersion, Key: c.opt.StateKey, Dirs: make(map[string]savedDir, len(c.dirs))}
	for dir, d := range c.dirs {
		// Entries are changed in place under mu, so copy them while holding it.
		st.Dirs[dir] = savedDir{Fetched: d.fetched, Entries: slices.Clone(d.entries)}
	}
	c.mu.Unlock()

	if err := writeState(c.opt.StateFile, &st); err != nil {
		return err
	}
	c.mu.Lock()
	c.savedEpoch, c.savedGen = epoch, gen
	c.mu.Unlock()
	return nil
}

func writeState(name string, st *savedState) (err error) {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), filepath.Base(name)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	zw := gzip.NewWriter(f)
	err = errors.Join(json.NewEncoder(zw).Encode(st), zw.Close())
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
