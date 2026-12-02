// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/JunoVM/junoworks/internal/engine"
	"github.com/JunoVM/junoworks/internal/store"
	"github.com/JunoVM/junoworks/internal/users"
)

const (
	cookieName = "jw_session"
	sessionTTL = 12 * time.Hour
)

// principal is an authenticated caller.
type principal struct {
	Actor string
	User  string
	Role  string
	Kind  string // session, bearer, socket
	CSRF  string // session only

	St  store.Store    // the user's own data
	Eng *engine.Engine // the user's own engine
}

type session struct {
	csrf    string
	user    string
	role    string
	expires time.Time
}

type account struct {
	name, role, hash, display string
	disabled                  bool
}

// Auth holds the local token and the browser sessions.
type Auth struct {
	Token string
	mu    sync.Mutex
	sess  map[string]session
	def   string // the user the local token belongs to
	accts []account
}

// SetDefault names the owner of the local token (an admin).
func (a *Auth) SetDefault(name string) { a.mu.Lock(); a.def = name; a.mu.Unlock() }

// AddUser registers a user by the hex SHA-256 of the token.
func (a *Auth) AddUser(name, role, hash string) {
	a.mu.Lock()
	a.accts = append(a.accts, account{name: name, role: role, hash: hash})
	a.mu.Unlock()
}

// SetAccount updates a user's live state: display name, disabled flag and,
// when hash is not empty, the token hash. Disabling ends its sessions.
func (a *Auth) SetAccount(name, display string, disabled bool, hash string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.accts {
		if a.accts[i].name != name {
			continue
		}
		a.accts[i].display, a.accts[i].disabled = display, disabled
		if hash != "" {
			a.accts[i].hash = hash
		}
	}
	if disabled || hash != "" {
		for k, v := range a.sess {
			if v.user == name {
				delete(a.sess, k)
			}
		}
	}
}

// SetDisplay sets the display name loaded from the users file.
func (a *Auth) SetDisplay(name, display string, disabled bool) {
	a.SetAccount(name, display, disabled, "")
}

// accountOf returns a user's display name and disabled flag.
func (a *Auth) accountOf(name string) (display string, disabled bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, u := range a.accts {
		if u.name == name {
			return u.display, u.disabled
		}
	}
	return "", false
}

// find resolves a token to a user and role.
func (a *Auth) find(token string) (name, role string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if eq(token, a.Token) {
		return a.def, users.Admin, true
	}
	h := users.Hash(token)
	for _, u := range a.accts {
		if eq(h, u.hash) && !u.disabled {
			return u.name, u.role, true
		}
	}
	return "", "", false
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// NewAuth makes an Auth with a fresh random token.
func NewAuth() *Auth { return &Auth{Token: randHex(32), sess: map[string]session{}} }

// StableToken returns the login token kept in dir/login-token (0600),
// creating it on first use. A file that is not a private regular file with a
// plausible token is an error, never silently replaced.
func StableToken(dir string) (string, error) {
	p := filepath.Join(dir, "login-token")
	fi, err := os.Lstat(p)
	if os.IsNotExist(err) {
		tok := randHex(32)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(tok + "\n")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return tok, err
	}
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s must be a regular file with mode 0600", p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if len(tok) < 32 {
		return "", fmt.Errorf("%s: token too short", p)
	}
	return tok, nil
}

// NewAuthToken makes an Auth around a given token.
func NewAuthToken(tok string) *Auth {
	a := NewAuth()
	a.Token = tok
	return a
}

func eq(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// Login exchanges the token for a session id and its CSRF token.
func (a *Auth) Login(token string) (id, csrf string, ok bool) {
	name, role, found := a.find(token)
	if !found {
		return "", "", false
	}
	id, csrf = randHex(32), randHex(32)
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, v := range a.sess {
		if time.Now().After(v.expires) {
			delete(a.sess, k)
		}
	}
	a.sess[id] = session{csrf: csrf, user: name, role: role, expires: time.Now().Add(sessionTTL)}
	return id, csrf, true
}

// Logout drops a session.
func (a *Auth) Logout(id string) {
	a.mu.Lock()
	delete(a.sess, id)
	a.mu.Unlock()
}

// Authenticate resolves the caller: unix socket peers were checked at accept;
// otherwise a bearer token or a session cookie.
func (a *Auth) Authenticate(r *http.Request, user string, viaSocket bool) *principal {
	if viaSocket {
		return &principal{Actor: "cli:" + user, User: user, Role: users.Admin, Kind: "socket"}
	}
	if h := r.Header.Get("Authorization"); len(h) > 7 && h[:7] == "Bearer " {
		if n, role, ok := a.find(h[7:]); ok {
			return &principal{Actor: "api:" + n, User: n, Role: role, Kind: "bearer"}
		}
		return nil
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sess[c.Value]
	if !ok || time.Now().After(s.expires) {
		delete(a.sess, c.Value)
		return nil
	}
	return &principal{Actor: "web:" + s.user, User: s.user, Role: s.role, Kind: "session", CSRF: s.csrf}
}

var (
	errOrigin   = errors.New("cross-origin request refused")
	errNoOrigin = errors.New("missing Origin")
)

// CheckOrigin rejects a state-changing request that did not come from our own
// origin. It returns errNoOrigin when the browser sent neither Origin nor
// Referer.
func CheckOrigin(r *http.Request) error {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return errOrigin
	}
	for _, h := range []string{"Origin", "Referer"} {
		v := r.Header.Get(h)
		if v == "" {
			continue
		}
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "http" || u.Host != r.Host {
			return errOrigin
		}
		return nil
	}
	return errNoOrigin
}

// CheckCSRF compares the request's token (header or form field) with the
// session's.
func CheckCSRF(r *http.Request, want string) bool {
	got := r.Header.Get("X-CSRF-Token")
	if got == "" {
		got = r.PostFormValue("csrf")
	}
	return want != "" && eq(got, want)
}

// RuntimeDir is $XDG_RUNTIME_DIR/junoworks (token and socket).
func RuntimeDir() (string, error) {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "junoworks"), nil
	}
	return fmt.Sprintf("/tmp/junoworks-%d", os.Getuid()), nil
}

// PrepareDir creates dir 0700 and refuses one that is not ours or is open.
func PrepareDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || !ok || int(sys.Uid) != os.Getuid() || st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s must be a directory owned by you with mode 0700", dir)
	}
	return nil
}

// WriteToken stores the token 0600 (atomic replace).
func WriteToken(dir, token string) (string, error) {
	if err := PrepareDir(dir); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "token")
	tmp := p + ".tmp"
	os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(token + "\n"); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return p, os.Rename(tmp, p)
}

// peerListener drops connections whose SO_PEERCRED uid is not ours.
type peerListener struct{ net.Listener }

func (l peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if sameUID(c) {
			return c, nil
		}
		c.Close()
	}
}

func sameUID(c net.Conn) bool {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return false
	}
	var cred *syscall.Ucred
	var gerr error
	if err := raw.Control(func(fd uintptr) {
		cred, gerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil || gerr != nil {
		return false
	}
	return int(cred.Uid) == os.Getuid()
}

// PeerListener wraps a unix listener so only same-uid peers are accepted.
func PeerListener(l net.Listener) net.Listener { return peerListener{l} }

// Listen opens the TCP listener. Only a loopback IPv4 address is accepted
// unless remote is set, which the caller must ask for explicitly.
func Listen(addr string, remote bool) (net.Listener, error) {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(h)
	if !remote && (ip == nil || ip.To4() == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("refusing to listen on %s: only 127.0.0.1 is allowed (use -insecure-remote to override)", addr)
	}
	return net.Listen("tcp4", addr)
}

func (a *Auth) roleOf(name string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if name == a.def {
		return users.Admin
	}
	for _, u := range a.accts {
		if u.name == name {
			return u.role
		}
	}
	return ""
}
