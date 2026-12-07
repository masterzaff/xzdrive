package api

import (
	"context"
	"sync"
	"time"

	"xzdrive/internal/backend"
	"xzdrive/internal/vfs"
)

const (
	// usageFresh is how long a drive's space is reused before asking the provider again.
	usageFresh = 10 * time.Minute
	// usageWait is how long listing drives waits for a provider's answer;
	// a slow one shows its last known value (or none) and fills in later.
	usageWait = 2 * time.Second
)

type usageJSON struct {
	Total *int64 `json:"total,omitempty"`
	Used  *int64 `json:"used,omitempty"`
	Free  *int64 `json:"free,omitempty"`
}

// usageCache keeps each drive's space by mount ID, so a rename keeps it.
type usageCache struct {
	mu sync.Mutex
	m  map[int64]*usageSlot
}

type usageSlot struct {
	u       *backend.Usage
	at      time.Time
	running chan struct{} // closed when the current fetch ends
}

// get returns m's space, fetching it if it's older than usageFresh and
// waiting up to wait for that. nil when the drive can't tell.
func (c *usageCache) get(ctx context.Context, m *vfs.Mount, wait time.Duration) *backend.Usage {
	a, ok := m.B.(backend.Abouter)
	if !ok || m.Err != nil {
		return nil
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[int64]*usageSlot{}
	}
	s := c.m[m.ID]
	if s == nil {
		s = &usageSlot{}
		c.m[m.ID] = s
	}
	if !s.at.IsZero() && time.Since(s.at) < usageFresh {
		u := s.u
		c.mu.Unlock()
		return u
	}
	if s.running == nil {
		done := make(chan struct{})
		s.running = done
		go func() {
			fctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			u, err := a.About(fctx)
			c.mu.Lock()
			defer c.mu.Unlock()
			if err == nil {
				s.u = &u
			}
			// A failure is also remembered for a while, so a drive that can't
			// tell isn't asked on every listing; the last good value stays.
			s.at = time.Now()
			s.running = nil
			close(done)
		}()
	}
	running := s.running
	c.mu.Unlock()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-running:
	case <-t.C:
	case <-ctx.Done():
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return s.u
}

func toUsageJSON(u *backend.Usage) *usageJSON {
	if u == nil || (u.Total == nil && u.Used == nil && u.Free == nil) {
		return nil
	}
	return &usageJSON{Total: u.Total, Used: u.Used, Free: u.Free}
}
