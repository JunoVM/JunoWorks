// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"strings"
	"testing"
	"time"

	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/users"
)

// Pages a viewer sees must not offer actions the server would refuse
// (403 requires role ...); an admin still sees all of them.
func TestRoleGatedActions(t *testing.T) {
	e := newEnv(t)
	vw := map[string]string{"Authorization": "Bearer " + e.addUser("vera", users.Viewer)}
	e.seed("vera")
	adm := map[string]string{"Authorization": "Bearer " + e.s.Auth.Token}
	e.seed(e.s.User)

	// dashboard: the prompt form and the quick-run buttons are operator-only
	if _, b := e.do("GET", "/", vw, ""); strings.Contains(b, `action="/prompt"`) ||
		strings.Contains(b, "/workflows/gate/run") || !strings.Contains(b, "Viewers cannot start runs") {
		t.Errorf("viewer dashboard keeps hidden actions: %s", b)
	}
	if _, b := e.do("GET", "/", adm, ""); !strings.Contains(b, `action="/prompt"`) ||
		!strings.Contains(b, "/workflows/gate/run") {
		t.Error("admin dashboard lost the run actions")
	}

	// workflow page: Run is operator-only, Edit and Delete are admin-only
	if _, b := e.do("GET", "/workflows/gate", vw, ""); strings.Contains(b, "Run</button>") ||
		strings.Contains(b, `href="/workflows/gate/edit"`) || strings.Contains(b, "/workflows/gate/delete") ||
		!strings.Contains(b, "Editing needs an admin") {
		t.Errorf("viewer workflow page keeps hidden actions: %s", b)
	}
	if _, b := e.do("GET", "/workflows/gate", adm, ""); !strings.Contains(b, "Run</button>") ||
		!strings.Contains(b, `href="/workflows/gate/edit"`) || !strings.Contains(b, "/workflows/gate/delete") {
		t.Error("admin workflow page lost the actions")
	}

	// workflows list: creating is admin-only
	if _, b := e.do("GET", "/workflows", vw, ""); strings.Contains(b, `href="/workflows/new"`) {
		t.Errorf("viewer workflows page keeps the create button: %s", b)
	}
	if _, b := e.do("GET", "/workflows", adm, ""); !strings.Contains(b, `href="/workflows/new"`) {
		t.Error("admin workflows page lost the create button")
	}

	// project page: "New workflow" is admin-only
	if _, b := e.do("GET", "/projects/p", vw, ""); strings.Contains(b, `href="/workflows/new?project=p"`) {
		t.Errorf("viewer project page keeps the create button: %s", b)
	}
	if _, b := e.do("GET", "/projects/p", adm, ""); !strings.Contains(b, `href="/workflows/new?project=p"`) {
		t.Error("admin project page lost the create button")
	}
}

// A truncated step log links to the existing full-log route.
func TestTruncatedLogLink(t *testing.T) {
	e := newEnv(t)
	h := map[string]string{"Authorization": "Bearer " + e.s.Auth.Token}
	e.st.PutRun(model.Run{ID: "bbbbbbbbbbbb", Workflow: "prompt", Project: "p", State: model.Succeeded,
		Created: time.Now(), Steps: []model.StepRun{{Name: "go", Kind: model.KindCell,
			State: model.Succeeded, LogTrunc: true}}})
	_, b := e.do("GET", "/runs/bbbbbbbbbbbb", h, "")
	if !strings.Contains(b, "Log truncated") ||
		!strings.Contains(b, `href="/runs/bbbbbbbbbbbb/steps/go/log"`) {
		t.Errorf("no full-log link: %s", b)
	}
}
