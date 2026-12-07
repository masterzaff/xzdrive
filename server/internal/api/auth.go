package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"golang.org/x/crypto/argon2"

	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/xzcrypt"
)

const (
	cookieName    = "xzd_session"
	metaLoginHash = "login.hash"
	minSecretLen  = 12
)

var (
	errUnauthorized = errors.New("not logged in")
	errForbidden    = errors.New("forbidden")
	errNotSetUp     = errors.New("xzdrive has not been set up")
	errAlreadySetUp = errors.New("xzdrive is already set up")
	errWrongLogin   = errors.New("wrong password")
)

// --- login password hash: time u32 | mem u32 | threads u8 | salt 16 | hash 32 ---

func hashPassword(pw string, p xzcrypt.Argon2Params) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	out := binary.BigEndian.AppendUint32(nil, p.Time)
	out = binary.BigEndian.AppendUint32(out, p.MemKiB)
	out = append(out, p.Threads)
	out = append(out, salt...)
	return append(out, argon2.IDKey([]byte(pw), salt, p.Time, p.MemKiB, p.Threads, 32)...), nil
}

func checkPassword(pw string, stored []byte) bool {
	if len(stored) != 4+4+1+16+32 {
		return false
	}
	t, mem, th := binary.BigEndian.Uint32(stored), binary.BigEndian.Uint32(stored[4:]), stored[8]
	// Refuse absurd parameters rather than burning CPU/RAM on a tampered row.
	if t == 0 || t > 64 || mem > 4<<20 || th == 0 {
		return false
	}
	salt, want := stored[9:25], stored[25:]
	got := argon2.IDKey([]byte(pw), salt, t, mem, th, 32)
	return subtle.ConstantTimeCompare(got, want) == 1
}

func (s *Server) isSetUp(ctx context.Context) (bool, error) {
	_, err := s.st.GetMeta(ctx, metaLoginHash)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// --- sessions ---

func hashToken(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

func (s *Server) startSession(ctx context.Context, w http.ResponseWriter) error {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw)
	exp := time.Now().Add(s.cfg.SessionTTL)
	if err := s.st.CreateSession(ctx, hashToken(tok), exp); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: tok, Path: "/", Expires: exp,
		HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (s *Server) authenticated(r *http.Request) (bool, error) {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return false, nil
	}
	return s.st.SessionValid(r.Context(), hashToken(c.Value))
}

func (s *Server) requireAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, err := s.authenticated(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !ok {
			s.fail(w, r, errUnauthorized)
			return
		}
		h(w, r)
	}
}

// --- handlers ---

func (s *Server) getStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	setUp, err := s.isSetUp(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	state, err := s.keys.State(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	auto, err := s.keys.AutoUnlock(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	authed, err := s.authenticated(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := map[string]any{
		"setUp": setUp, "encryption": state, "autoUnlock": auto,
		"authenticated": authed, "version": s.cfg.Version,
	}
	if u := s.webURL(); u != "" {
		out["webUrl"] = u
	}
	writeJSON(w, http.StatusOK, out)
}

// webURL is where the web app is, for apps that link to it: the first
// allowed origin (a web app on its own host), else the API's public URL
// (the web app served from the same origin). Empty when neither is set.
func (s *Server) webURL() string {
	if len(s.cfg.AllowedOrigins) > 0 {
		return s.cfg.AllowedOrigins[0]
	}
	return s.cfg.PublicURL
}

// limited runs fn unless the client has too many recent failures, and
// counts a failure when fn reports a wrong credential.
func (s *Server) limited(r *http.Request, fn func() error) error {
	ip := s.clientIP(r)
	if !s.limiter.Allow(ip) {
		return errTooMany
	}
	err := fn()
	if errors.Is(err, errWrongLogin) || errors.Is(err, errForbidden) || errors.Is(err, xzcrypt.ErrWrongKey) {
		s.limiter.Fail(ip)
	}
	return err
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetupToken  string `json:"setupToken"`
		Password    string `json:"password"`
		Passphrase  string `json:"passphrase"`
		AutoUnlock  *bool  `json:"autoUnlock"`
		RecoveryKit string `json:"recoveryKit"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	var kit string
	err := s.limited(r, func() error {
		s.setupMu.Lock()
		defer s.setupMu.Unlock()
		ctx := r.Context()
		if done, err := s.isSetUp(ctx); err != nil {
			return err
		} else if done {
			return errAlreadySetUp
		}
		if s.cfg.SetupToken == "" || subtle.ConstantTimeCompare([]byte(req.SetupToken), []byte(s.cfg.SetupToken)) != 1 {
			return errForbidden
		}
		if len(req.Password) < minSecretLen || len(req.Passphrase) < minSecretLen {
			return badRequest("password and passphrase need at least %d characters", minSecretLen)
		}
		if req.Password == req.Passphrase {
			return badRequest("use a different password and encryption passphrase")
		}
		auto := req.AutoUnlock == nil || *req.AutoUnlock

		state, err := s.keys.State(ctx)
		if err != nil {
			return err
		}
		switch {
		case state != keys.StateUninitialized:
			// A previous setup created the key but didn't finish: prove the
			// passphrase and carry on with the existing key.
			if err := s.keys.Unlock(ctx, []byte(req.Passphrase)); err != nil {
				return err
			}
			if err := s.keys.SetAutoUnlock(ctx, auto); err != nil {
				return err
			}
			kit, err = s.keys.RecoveryKit(ctx)
		case req.RecoveryKit != "":
			kit, err = s.keys.Restore(ctx, req.RecoveryKit, []byte(req.Passphrase), auto)
		default:
			kit, err = s.keys.Setup(ctx, []byte(req.Passphrase), auto)
		}
		if err != nil {
			return err
		}
		h, err := hashPassword(req.Password, s.cfg.Argon)
		if err != nil {
			return err
		}
		if err := s.st.SetMeta(ctx, metaLoginHash, h); err != nil {
			return err
		}
		return s.startSession(ctx, w)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"recoveryKit": kit})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	err := s.limited(r, func() error {
		stored, err := s.st.GetMeta(r.Context(), metaLoginHash)
		if errors.Is(err, store.ErrNotFound) {
			return errNotSetUp
		}
		if err != nil {
			return err
		}
		if !checkPassword(req.Password, stored) {
			return errWrongLogin
		}
		return s.startSession(r.Context(), w)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		if err := s.st.DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

// getEncryption describes the encryption setup for the Settings page.
func (s *Server) getEncryption(w http.ResponseWriter, r *http.Request) {
	state, err := s.keys.State(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	auto, err := s.keys.AutoUnlock(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	dir := s.keys.KeyDir()
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": state, "autoUnlock": auto, "keyDir": dir})
}

func (s *Server) unlock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.limited(r, func() error { return s.keys.Unlock(r.Context(), []byte(req.Passphrase)) }); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) lock(w http.ResponseWriter, r *http.Request) {
	s.keys.Lock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getRecoveryKit(w http.ResponseWriter, r *http.Request) {
	kit, err := s.keys.RecoveryKit(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"recoveryKit": kit})
}

func (s *Server) changePassphrase(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldPassphrase string `json:"oldPassphrase"`
		NewPassphrase string `json:"newPassphrase"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(req.NewPassphrase) < minSecretLen {
		s.fail(w, r, badRequest("the passphrase needs at least %d characters", minSecretLen))
		return
	}
	var kit string
	err := s.limited(r, func() (err error) {
		kit, err = s.keys.ChangePassphrase(r.Context(), []byte(req.OldPassphrase), []byte(req.NewPassphrase))
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"recoveryKit": kit})
}

func (s *Server) setAutoUnlock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.keys.SetAutoUnlock(r.Context(), req.Enabled); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
