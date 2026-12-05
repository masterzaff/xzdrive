package api

// Google Drive connect flow.
//
// The owner registers their own Google Cloud OAuth client (type "Web
// application") once; its ID and secret are sealed with the server secret.
// Connecting a drive is an authorization-code flow with PKCE whose redirect
// lands on the web app (an https origin Google accepts, unlike a homelab IP),
// which posts the code back here to finish:
//
//	POST /v1/google/connect        -> {authUrl}; browser goes to Google
//	Google -> <web app>/oauth/google?state&code
//	POST /v1/google/connect/finish -> exchanges the code, creates the mount

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"xzdrive/internal/store"
	"xzdrive/internal/vfs"
)

const (
	googleClientMeta = "google.client"
	googleClientAAD  = "google-oauth-client"
	// Full Drive access: needed to see files xzdrive didn't create.
	googleDriveScope = "https://www.googleapis.com/auth/drive"
	connectTTL       = 15 * time.Minute
	maxPendingConn   = 32
)

type googleClient struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

type pendingConnect struct {
	name, root     string
	encryptDefault bool
	redirectURI    string
	verifier       string
	client         googleClient
	expires        time.Time
}

type connects struct {
	mu      sync.Mutex
	pending map[string]*pendingConnect
}

// add stores p under a new random state.
func (c *connects) add(p *pendingConnect) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		c.pending = map[string]*pendingConnect{}
	}
	now := time.Now()
	for k, v := range c.pending {
		if now.After(v.expires) {
			delete(c.pending, k)
		}
	}
	for len(c.pending) >= maxPendingConn { // drop the oldest
		var oldest string
		for k, v := range c.pending {
			if oldest == "" || v.expires.Before(c.pending[oldest].expires) {
				oldest = k
			}
		}
		delete(c.pending, oldest)
	}
	var b [24]byte
	_, _ = rand.Read(b[:])
	state := base64.RawURLEncoding.EncodeToString(b[:])
	c.pending[state] = p
	return state
}

// take removes and returns the pending connect for state, if still valid.
func (c *connects) take(state string) (*pendingConnect, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.pending[state]
	delete(c.pending, state)
	if !ok || time.Now().After(p.expires) {
		return nil, false
	}
	return p, true
}

func (s *Server) loadGoogleClient(ctx context.Context) (googleClient, bool, error) {
	blob, err := s.st.GetMeta(ctx, googleClientMeta)
	if errors.Is(err, store.ErrNotFound) {
		return googleClient{}, false, nil
	}
	if err != nil {
		return googleClient{}, false, err
	}
	raw, err := s.keys.OpenSecret(blob, googleClientAAD)
	if err != nil {
		return googleClient{}, false, err
	}
	var c googleClient
	if err := json.Unmarshal(raw, &c); err != nil {
		return googleClient{}, false, err
	}
	return c, true, nil
}

type googleClientJSON struct {
	Configured bool   `json:"configured"`
	ClientID   string `json:"clientId,omitempty"`
}

func (s *Server) getGoogleClient(w http.ResponseWriter, r *http.Request) {
	c, ok, err := s.loadGoogleClient(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, googleClientJSON{Configured: ok, ClientID: c.ClientID})
}

func (s *Server) setGoogleClient(w http.ResponseWriter, r *http.Request) {
	var req googleClient
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	req.ClientID, req.ClientSecret = strings.TrimSpace(req.ClientID), strings.TrimSpace(req.ClientSecret)
	if req.ClientID == "" || req.ClientSecret == "" {
		s.fail(w, r, badRequest("clientId and clientSecret are required"))
		return
	}
	raw, _ := json.Marshal(req)
	blob, err := s.keys.SealSecret(raw, googleClientAAD)
	if err == nil {
		err = s.st.SetMeta(r.Context(), googleClientMeta, blob)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, googleClientJSON{Configured: true, ClientID: req.ClientID})
}

func (s *Server) oauthConfig(c googleClient, redirectURI string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		Endpoint:     s.googleEndpoint,
		RedirectURL:  redirectURI,
		Scopes:       []string{googleDriveScope},
	}
}

func (s *Server) startGoogleConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string `json:"name"`
		Root           string `json:"root"`
		EncryptDefault bool   `json:"encryptDefault"`
		RedirectURI    string `json:"redirectUri"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.vfs.CheckMountName(req.Name); err != nil {
		s.fail(w, r, err)
		return
	}
	// The code is sent to the redirect URI, so it must be our own web app.
	u, err := url.Parse(req.RedirectURI)
	if err != nil || u.Scheme == "" || u.Host == "" || !s.originAllowed(u.Scheme+"://"+u.Host) {
		s.fail(w, r, badRequest("redirectUri must be on an allowed web app origin"))
		return
	}
	c, ok, err := s.loadGoogleClient(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		s.fail(w, r, badRequest("set up a Google OAuth client first"))
		return
	}
	p := &pendingConnect{
		name: req.Name, root: strings.Trim(req.Root, "/"), encryptDefault: req.EncryptDefault,
		redirectURI: req.RedirectURI, verifier: oauth2.GenerateVerifier(), client: c,
		expires: time.Now().Add(connectTTL),
	}
	state := s.connects.add(p)
	authURL := s.oauthConfig(c, req.RedirectURI).AuthCodeURL(state,
		oauth2.AccessTypeOffline,
		// Always show consent so Google returns a refresh token, even when
		// this account connected before.
		oauth2.SetAuthURLParam("prompt", "consent"),
		oauth2.S256ChallengeOption(p.verifier),
	)
	writeJSON(w, http.StatusOK, map[string]string{"authUrl": authURL})
}

func (s *Server) finishGoogleConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		State string `json:"state"`
		Code  string `json:"code"`
	}
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	p, ok := s.connects.take(req.State)
	if !ok {
		s.fail(w, r, badRequest("this sign-in link expired or was already used; start again"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tok, err := s.oauthConfig(p.client, p.redirectURI).Exchange(ctx, req.Code, oauth2.VerifierOption(p.verifier))
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			msg := re.ErrorCode
			if re.ErrorDescription != "" {
				msg += ": " + re.ErrorDescription
			}
			s.fail(w, r, badRequest("Google refused the sign-in (%s)", msg))
			return
		}
		s.fail(w, r, err)
		return
	}
	if tok.RefreshToken == "" {
		s.fail(w, r, badRequest("Google didn't return a refresh token; remove xzdrive's access in your Google account settings and try again"))
		return
	}
	rawTok, _ := json.Marshal(tok)
	m, err := s.createMountFn(r.Context(), vfs.MountConfig{
		Name: p.name, Type: "drive", Root: p.root, EncryptDefault: p.encryptDefault,
		Options: map[string]string{
			"client_id":     p.client.ClientID,
			"client_secret": p.client.ClientSecret,
			"scope":         "drive",
			"token":         string(rawTok),
			// Google Docs/Sheets have no fixed size or bytes to encrypt;
			// hide them until they're supported.
			"skip_gdocs": "true",
		},
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toMountJSON(m))
}
