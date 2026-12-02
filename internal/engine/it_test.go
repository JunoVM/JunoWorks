// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
)

func wait(t *testing.T, st store.Store, id string, f func(model.Run) bool) model.Run {
	t.Helper()
	for end := time.Now().Add(120 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if r, err := st.Run(id); err == nil && f(r) {
			return r
		}
	}
	t.Fatal("timeout waiting for run")
	return model.Run{}
}

// TestCellWorkflow runs cell steps and an approval in real cells.
func TestCellWorkflow(t *testing.T) {
	if os.Getenv("JUNOWORKS_IT") == "" {
		t.Skip("set JUNOWORKS_IT=1 (and JUNO_BIN) to run")
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if err := st.PutProject(model.Project{Name: "p", Workspace: ws}); err != nil {
		t.Fatal(err)
	}
	w, err := model.ParseWorkflow("name = w\nproject = p\n[step a]\nrun = echo hello\n[step gate]\nkind = approval\nafter = a\n[step b]\nrun = true\nafter = gate\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutWorkflow(*w); err != nil {
		t.Fatal(err)
	}
	e := New(Config{Store: st})
	r, err := e.Start("w", "tester")
	if err != nil {
		t.Fatal(err)
	}
	wait(t, st, r.ID, func(r model.Run) bool {
		for _, s := range r.Steps {
			if s.Name == "gate" && s.State == model.Waiting {
				return true
			}
		}
		return false
	})
	if err := e.Decide(r.ID, "gate", "tester", true); err != nil {
		t.Fatal(err)
	}
	done := wait(t, st, r.ID, func(r model.Run) bool { return r.State != model.Running })
	if done.State != model.Succeeded {
		t.Fatalf("state %s: %+v", done.State, done.Steps)
	}
	if b, _ := st.Log(r.ID, "a"); string(b) == "" {
		t.Fatal("empty log")
	}
	e.Shutdown(5 * time.Second)
}

// TestSnapshotForkVariants runs a cell, snapshots it once stopped, and forks
// two variants from the snapshot in parallel.
func TestSnapshotForkVariants(t *testing.T) {
	if os.Getenv("JUNOWORKS_IT") == "" {
		t.Skip("set JUNOWORKS_IT=1 (and JUNO_BIN) to run")
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutProject(model.Project{Name: "p", Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	helper, err := filepath.Abs(filepath.Join(filepath.Dir(os.Getenv("JUNO_BIN")), "juno_helper"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(helper); err != nil {
		t.Skip("no static helper next to JUNO_BIN")
	}
	layer := t.TempDir()
	if err := os.Mkdir(filepath.Join(layer, "data"), 0o777); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(layer, "data"), 0o777)
	opt := "option = --root overlay --layer " + layer + " --bind-ro " + helper + ":/helper --landlock-rw /data\n"
	w, err := model.ParseWorkflow("name = w\nproject = p\n" +
		"[step build]\n" + opt + "run = /helper writefile /data/f\n" +
		"[step snap]\nkind = snapshot\nof = build\nafter = build\n" +
		"[step v1]\nkind = fork\nfrom = snap\nafter = snap\nvariant = one\nrun = /helper readfile /data/f\n" +
		"[step v2]\nkind = fork\nfrom = snap\nafter = snap\nvariant = two\nrun = /helper readfile /data/f\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutWorkflow(*w); err != nil {
		t.Fatal(err)
	}
	e := New(Config{Store: st})
	r, err := e.Start("w", "tester")
	if err != nil {
		t.Fatal(err)
	}
	done := wait(t, st, r.ID, func(r model.Run) bool { return r.State != model.Running })
	if done.State != model.Succeeded {
		for _, sr := range done.Steps {
			b, _ := st.Log(r.ID, sr.Name)
			t.Logf("%s %s %q log %q", sr.Name, sr.State, sr.Error, b)
		}
	}
	if done.State != model.Succeeded {
		t.Fatalf("state %s: %+v", done.State, done.Steps)
	}
	for v, want := range map[string]string{"v1": "", "v2": ""} {
		b, _ := st.Log(r.ID, v)
		_ = want
		if !strings.Contains(string(b), "read ok") {
			t.Errorf("%s log %q", v, b)
		}
	}
	if s := done.Step("snap"); s.Snapshot != "snap" || s.Cell == "" {
		t.Errorf("snap %+v", s)
	}
	cells, _ := e.juno.List(context.Background())
	for _, c := range cells {
		if strings.HasPrefix(c.Name, "jw-"+r.ID) {
			t.Errorf("cell %s left behind", c.Name)
		}
	}
	e.Shutdown(5 * time.Second)
}
