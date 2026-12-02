// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JunoVM/junoworks/internal/engine"
	"github.com/JunoVM/junoworks/internal/store"
)

func TestEveryPageRenders(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuth()
	s, _ := New(st, engine.New(engine.Config{Store: st}), a)
	ts := httptest.NewServer(s.Handler(false))
	defer ts.Close()
	s.AllowAddr(ts.Listener.Addr())
	e := &env{t: t, s: s, ts: ts, cl: ts.Client()}
	h := map[string]string{"Authorization": "Bearer " + a.Token}
	e.do("POST", "/api/projects", h, `{"name":"p","workspace":"`+t.TempDir()+`"}`)
	e.do("POST", "/api/workflows", h, `{"text":"name = w\nproject = p\n\n[step a]\nkind = cell\nrun = true\n"}`)
	for _, p := range []string{"/", "/api/dashboard", "/users", "/projects", "/projects/p", "/workflows", "/workflows/w", "/workflows/w/edit", "/workflows/new", "/runs", "/audit"} {
		r, b := e.do("GET", p, h, "")
		if r.StatusCode != 200 || strings.Contains(b, "render error") {
			t.Errorf("%s: status %d, render error %v", p, r.StatusCode, strings.Contains(b, "render error"))
		}
	}
}

func TestNewProjectDefaults(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	e := newEnv(t)
	_, b := e.do("GET", "/projects", map[string]string{"Authorization": "Bearer " + e.s.Auth.Token}, "")
	for _, want := range []string{`value="openai"`, "write=ask", "network=ask"} {
		if !strings.Contains(b, want) {
			t.Errorf("create form lacks default %q", want)
		}
	}
	ws, err := defaultWorkspace("p1")
	if err != nil || !strings.HasSuffix(ws, "/junoworks/p1") {
		t.Fatalf("defaultWorkspace: %q %v", ws, err)
	}
}

func TestLoginLink(t *testing.T) {
	e := newEnv(t)
	r, _ := e.do("GET", "/login?token=nope", nil, "")
	if r.StatusCode != 401 {
		t.Fatalf("bad token: status %d", r.StatusCode)
	}
	r, _ = e.do("GET", "/login?token="+e.s.Auth.Token, nil, "")
	if r.StatusCode != 303 || r.Header.Get("Location") != "/" || len(r.Cookies()) == 0 {
		t.Fatalf("login link: status %d location %q cookies %d", r.StatusCode, r.Header.Get("Location"), len(r.Cookies()))
	}
}
