package jobs

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"

	"github.com/rclone/rclone/fs/fserrors"

	"xzdrive/internal/backend"
	"xzdrive/internal/keys"
	"xzdrive/internal/vfs"
)

// Class says what to do after a failed attempt.
type Class int

const (
	// Retry: likely to pass later (network, rate limits, provider errors).
	Retry Class = iota
	// Fail: trying again won't help until something changes.
	Fail
	// Waiting: blocked on the user (encryption locked); doesn't use up an attempt.
	Waiting
	// Throttled: the provider is rate limiting; waits a while without
	// using up an attempt.
	Throttled
)

type permanent struct{ err error }

func (p permanent) Error() string { return p.err.Error() }
func (p permanent) Unwrap() error { return p.err }

// Permanent marks err as not worth retrying.
func Permanent(err error) error { return permanent{err} }

// quotaHints are provider messages meaning the destination is full.
var quotaHints = []string{"storageQuotaExceeded", "quotaExceeded", "Insufficient Storage", "insufficient storage", "no space left"}

func isQuota(err error) bool {
	s := err.Error()
	for _, h := range quotaHints {
		if strings.Contains(s, h) {
			return true
		}
	}
	return false
}

func isNetwork(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded)
}

func isRateLimit(err error) bool {
	s := err.Error()
	return strings.Contains(s, "rateLimitExceeded") || strings.Contains(s, "userRateLimitExceeded") ||
		strings.Contains(s, "429") || strings.Contains(s, "Too Many Requests")
}

// Classify decides whether a failed attempt is retried.
func Classify(err error) Class {
	var p permanent
	switch {
	case errors.Is(err, keys.ErrLocked):
		return Waiting
	case isRateLimit(err):
		return Throttled
	case errors.As(err, &p), isQuota(err),
		errors.Is(err, backend.ErrNotFound), errors.Is(err, backend.ErrExists),
		errors.Is(err, backend.ErrIsDir), errors.Is(err, backend.ErrNotDir), errors.Is(err, backend.ErrUnsupported),
		errors.Is(err, vfs.ErrBadPath), errors.Is(err, vfs.ErrIsRoot), errors.Is(err, ErrUnknownKind):
		return Fail
	case fserrors.IsNoRetryError(err), fserrors.IsFatalError(err):
		return Fail
	}
	// Everything else (network trouble, rate limits, 5xx, a copy that
	// didn't verify, a drive that's offline) is worth another go.
	return Retry
}

// Explain turns an error into a sentence for the activity list.
func Explain(err error) string {
	switch {
	case errors.Is(err, keys.ErrLocked):
		return "Encryption is locked. It continues once you unlock."
	case isQuota(err):
		return "The destination drive is out of space."
	case errors.Is(err, backend.ErrExists):
		return "Something with the same name is already at the destination."
	case errors.Is(err, backend.ErrNotFound):
		return "A file or folder it needed is gone. It may have been moved or deleted elsewhere."
	case errors.Is(err, vfs.ErrVerify):
		return "A copy didn't match its original, so the original was kept."
	case errors.Is(err, vfs.ErrBadPath), errors.Is(err, vfs.ErrIsRoot):
		return "The source or destination isn't valid for this."
	case errors.Is(err, backend.ErrUnsupported):
		return "The drive doesn't support this."
	case isRateLimit(err):
		return "The provider is limiting requests for now. It continues on its own."
	case isNetwork(err):
		return "Couldn't reach the provider, or the connection was too slow."
	case strings.Contains(err.Error(), "is unavailable"):
		return "The drive is unavailable."
	}
	return "Something went wrong. See the details."
}
