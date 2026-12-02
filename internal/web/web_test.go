// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JunoVM/junoworks/internal/engine"
	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
)

type env struct {
	t    *testing.T
	s    *Server
	st   *store.File
	ts   *httptest.Server
	cl   *http.Client
	csrf string
}

func newEnv(t *testing.T) *env { return newEnvSock(t, "") }

func newEnvSock(t *testing.T, sock string) *env {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng := engine.New(engine.Config{Store: st, JunocodeSock: sock})
	s, err := New(st, eng, NewAuth())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler(false))
	t.Cleanup(ts.Close)
	s.AllowAddr(ts.Listener.Addr())
	return &env{t: t, s: s, st: st, ts: ts, cl: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (e *env) do(method, path string, hdr map[string]string, body string) (*http.Response, string) {
	req, _ := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.cl.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (e *env) login() map[string]string {
	resp, _ := e.do("POST", "/login", map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": e.ts.URL},
		url.Values{"token": {e.s.Auth.Token}}.Encode())
	if resp.StatusCode != 303 {
		e.t.Fatalf("login %d", resp.StatusCode)
	}
	var ck *http.Cookie
	for _, c := range resp.Cookies() {
		ck = c
	}
	if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode {
		e.t.Fatalf("cookie %+v", ck)
	}
	h := map[string]string{"Cookie": ck.Name + "=" + ck.Value, "Origin": e.ts.URL}
	_, b := e.do("GET", "/api/session", h, "")
	i := strings.Index(b, `"csrf":"`)
	e.csrf = b[i+8 : i+8+64]
	return h
}

func TestAuthRequired(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/api/projects", "/api/audit", "/api/runs"} {
		if r, _ := e.do("GET", p, nil, ""); r.StatusCode != 401 {
			t.Errorf("%s: %d", p, r.StatusCode)
		}
	}
	if r, _ := e.do("GET", "/projects", nil, ""); r.StatusCode != 303 || r.Header.Get("Location") != "/login" {
		t.Errorf("page: %d", r.StatusCode)
	}
	if r, _ := e.do("GET", "/api/projects", map[string]string{"Authorization": "Bearer nope"}, ""); r.StatusCode != 401 {
		t.Errorf("bad bearer %d", r.StatusCode)
	}
	if r, _ := e.do("GET", "/api/projects", map[string]string{"Authorization": "Bearer " + e.s.Auth.Token}, ""); r.StatusCode != 200 {
		t.Errorf("bearer %d", r.StatusCode)
	}
	if r, _ := e.do("POST", "/login", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, "token=bad"); r.StatusCode != 401 {
		t.Errorf("bad login %d", r.StatusCode)
	}
}

func TestHeadersAndHost(t *testing.T) {
	e := newEnv(t)
	r, _ := e.do("GET", "/login", nil, "")
	if !strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src 'self'") ||
		r.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("%v", r.Header)
	}
	req, _ := http.NewRequest("GET", e.ts.URL+"/login", nil)
	req.Host = "evil.example"
	resp, _ := e.cl.Do(req)
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("rebinding host: %d", resp.StatusCode)
	}
}

func TestCSRFAndOrigin(t *testing.T) {
	e := newEnv(t)
	h := e.login()
	dir := t.TempDir()
	body := `{"name":"p1","workspace":"` + dir + `"}`
	js := func(m map[string]string) map[string]string {
		m["Content-Type"] = "application/json"
		for k, v := range h {
			if _, ok := m[k]; !ok && v != "" {
				m[k] = v
			}
		}
		return m
	}
	// cookie without CSRF header
	if r, _ := e.do("POST", "/api/projects", js(map[string]string{}), body); r.StatusCode != 403 {
		t.Errorf("no csrf: %d", r.StatusCode)
	}
	// wrong CSRF
	if r, _ := e.do("POST", "/api/projects", js(map[string]string{"X-CSRF-Token": strings.Repeat("0", 64)}), body); r.StatusCode != 403 {
		t.Errorf("wrong csrf: %d", r.StatusCode)
	}
	// right CSRF, foreign origin
	if r, _ := e.do("POST", "/api/projects", js(map[string]string{"X-CSRF-Token": e.csrf, "Origin": "http://evil.example"}), body); r.StatusCode != 403 {
		t.Errorf("foreign origin: %d", r.StatusCode)
	}
	if r, _ := e.do("POST", "/api/projects", js(map[string]string{"X-CSRF-Token": e.csrf, "Origin": "null"}), body); r.StatusCode != 403 {
		t.Errorf("null origin: %d", r.StatusCode)
	}
	// right CSRF, foreign Referer only
	hh := js(map[string]string{"X-CSRF-Token": e.csrf})
	delete(hh, "Origin")
	hh["Referer"] = "http://evil.example/x"
	if r, _ := e.do("POST", "/api/projects", hh, body); r.StatusCode != 403 {
		t.Errorf("foreign referer: %d", r.StatusCode)
	}
	// cookie with no origin at all
	delete(hh, "Referer")
	if r, _ := e.do("POST", "/api/projects", hh, body); r.StatusCode != 403 {
		t.Errorf("no origin: %d", r.StatusCode)
	}
	// good
	if r, b := e.do("POST", "/api/projects", js(map[string]string{"X-CSRF-Token": e.csrf}), body); r.StatusCode != 201 {
		t.Errorf("good: %d %s", r.StatusCode, b)
	}
	// form post without the field
	f := url.Values{"name": {"p2"}, "workspace": {dir}}
	fh := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Cookie": h["Cookie"], "Origin": e.ts.URL}
	if r, _ := e.do("POST", "/projects", fh, f.Encode()); r.StatusCode != 403 {
		t.Errorf("form no csrf: %d", r.StatusCode)
	}
	f.Set("csrf", e.csrf)
	if r, _ := e.do("POST", "/projects", fh, f.Encode()); r.StatusCode != 303 {
		t.Errorf("form good: %d", r.StatusCode)
	}
}

func TestCheckOriginUnit(t *testing.T) {
	mk := func(h map[string]string) *http.Request {
		r := httptest.NewRequest("POST", "http://127.0.0.1:1/x", bytes.NewReader(nil))
		r.Host = "127.0.0.1:1"
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return r
	}
	if CheckOrigin(mk(map[string]string{"Origin": "http://127.0.0.1:1"})) != nil {
		t.Error("same origin refused")
	}
	if CheckOrigin(mk(map[string]string{"Origin": "http://127.0.0.1:2"})) == nil {
		t.Error("other port accepted")
	}
	if CheckOrigin(mk(map[string]string{"Origin": "https://127.0.0.1:1"})) == nil {
		t.Error("other scheme accepted")
	}
	if CheckOrigin(mk(map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "http://127.0.0.1:1"})) == nil {
		t.Error("cross-site accepted")
	}
	if CheckOrigin(mk(nil)) != errNoOrigin {
		t.Error("missing origin")
	}
}

const hostile = `<script>alert(1)</script>"><img src=x onerror=alert(2)>`

func TestEscaping(t *testing.T) {
	e := newEnv(t)
	h := e.login()
	// a run record with hostile names, messages and log content
	r := model.Run{ID: "00000000abcd", Workflow: hostile, Project: hostile, State: model.Failed, Actor: hostile,
		Created: time.Now(), Steps: []model.StepRun{
			{Name: hostile, Kind: "cell", State: model.Failed, Error: hostile, Cell: hostile, Artifacts: []string{hostile}},
			{Name: "gate", Kind: "approval", State: model.Waiting, Message: hostile, DecidedBy: hostile}}}
	e.st.PutRun(r)
	e.st.AppendEvent(r.ID, model.Event{Type: "run", Step: hostile, Msg: hostile})
	// log is stored under a legal step name but shown under the hostile one
	e.st.SetLog(r.ID, "gate", []byte(hostile))
	r.Steps[1].Kind = "cell"
	r.Steps[0].Name = "gate"
	e.st.PutRun(r)
	e.st.AppendAudit(model.AuditEntry{Kind: hostile, Actor: hostile, Run: r.ID, Step: hostile, Detail: hostile})
	for _, p := range []string{"/runs/" + r.ID, "/audit", "/runs", "/projects"} {
		resp, b := e.do("GET", p, h, "")
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", p, resp.StatusCode)
		}
		if strings.Contains(b, "<script>alert") || strings.Contains(b, "<img src=x") {
			t.Errorf("%s: unescaped content", p)
		}
	}
	_, b := e.do("GET", "/runs/"+r.ID, h, "")
	if !strings.Contains(b, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("log content not shown escaped")
	}
	// the page carries no inline script and no inline handler
	if strings.Contains(b, "<script>") || strings.Contains(b, " onclick=") {
		t.Error("inline script in page")
	}
}

func TestArtifactWhitelist(t *testing.T) {
	e := newEnv(t)
	h := e.login()
	r := model.Run{ID: "00000000abce", Workflow: "w", Project: "p", State: model.Succeeded, Created: time.Now(),
		Steps: []model.StepRun{{Name: "a", Kind: "cell", State: model.Succeeded, Artifacts: []string{"o.txt"}}}}
	e.st.PutRun(r)
	d, _ := e.st.ArtifactDir(r.ID, "a")
	os.WriteFile(d+"/o.txt", []byte("<b>x</b>"), 0o600)
	os.WriteFile(d+"/secret", []byte("s"), 0o600)
	resp, b := e.do("GET", "/runs/"+r.ID+"/artifacts/a/o.txt", h, "")
	if resp.StatusCode != 200 || b != "<b>x</b>" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
		resp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	for _, p := range []string{"secret", "../a/o.txt", "..%2fa%2fo.txt"} {
		if resp, _ := e.do("GET", "/runs/"+r.ID+"/artifacts/a/"+p, h, ""); resp.StatusCode == 200 {
			t.Errorf("%s served", p)
		}
	}
}
