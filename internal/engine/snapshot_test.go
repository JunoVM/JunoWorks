// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package engine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/JunoVM/JunoVM/go"
	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
)

type fakeCells struct {
	mu      sync.Mutex
	snaps   []string
	forks   []string
	removed []string
	snapErr error
	forkErr error
}

func (f *fakeCells) Start(context.Context, junogo.Spec) (junogo.Started, error) {
	return junogo.Started{}, errors.New("unused")
}

func (f *fakeCells) Remove(_ context.Context, name string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, name)
	return nil
}

func (f *fakeCells) Snapshot(_ context.Context, name, tag string) (junogo.SnapshotInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snaps = append(f.snaps, name+"@"+tag)
	return junogo.SnapshotInfo{Tag: tag, Size: 7}, f.snapErr
}

func (f *fakeCells) Fork(_ context.Context, name, tag string, s junogo.Spec) (junogo.Started, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forks = append(f.forks, name+"@"+tag+"->"+s.Name+" "+strings.Join(s.Options, " "))
	return junogo.Started{}, f.forkErr
}

const variantsWF = `name = w
project = p
[step build]
run = make
[step snap]
kind = snapshot
of = build
after = build
[step v1]
kind = fork
from = snap
after = snap
variant = fast
run = try
option = --mem 1G
env = A=1
timeout = 9
`

func ctlFor(t *testing.T, f *fakeCells, buildCell string) *runCtl {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wf, err := model.ParseWorkflow(variantsWF)
	if err != nil {
		t.Fatal(err)
	}
	e := New(Config{Store: st})
	e.cells = f
	run := model.Run{ID: "r1", Workflow: "w", State: model.Running}
	for _, s := range wf.Steps {
		run.Steps = append(run.Steps, model.StepRun{Name: s.Name, Kind: s.Kind, State: model.Pending, From: s.From, Variant: s.Variant})
	}
	run.Step("build").Cell = buildCell
	run.Step("build").State = model.Succeeded
	ctx, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(nil) })
	return &runCtl{e: e, ctx: ctx, cancel: cancel, wf: *wf, run: run, proj: model.Project{Name: "p"},
		appr: map[string]chan bool{}, agents: map[string]*agentCtl{}, done: make(chan struct{})}
}

func TestSnapshotStep(t *testing.T) {
	f := &fakeCells{}
	c := ctlFor(t, f, "jw-r1-build")
	c.run.Step("snap").State = model.Queued
	c.snapshot(c.wf.Steps[1])
	s := c.run.Step("snap")
	if s.State != model.Succeeded || s.Snapshot != "snap" || s.Cell != "jw-r1-build" {
		t.Fatalf("%+v", s)
	}
	if len(f.snaps) != 1 || f.snaps[0] != "jw-r1-build@snap" {
		t.Fatalf("snaps %v", f.snaps)
	}
	if !c.keeps("build") || c.keeps("v1") {
		t.Fatal("keeps")
	}
	c.removeKept()
	if len(f.removed) != 1 || f.removed[0] != "jw-r1-build" {
		t.Fatalf("removed %v", f.removed)
	}
}

func TestSnapshotErrors(t *testing.T) {
	f := &fakeCells{snapErr: &junogo.Error{Code: "NOT_STOPPED", Msg: "cell is running"}}
	c := ctlFor(t, f, "jw-r1-build")
	c.snapshot(c.wf.Steps[1])
	if s := c.run.Step("snap"); s.State != model.Failed || !strings.Contains(s.Error, "NOT_STOPPED") {
		t.Fatalf("%+v", s)
	}
	c = ctlFor(t, &fakeCells{}, "")
	c.snapshot(c.wf.Steps[1])
	if s := c.run.Step("snap"); s.State != model.Failed || !strings.Contains(s.Error, "no cell") {
		t.Fatalf("%+v", s)
	}
}

func TestForkStep(t *testing.T) {
	f := &fakeCells{forkErr: errors.New("boom")}
	c := ctlFor(t, f, "jw-r1-build")
	snap := c.run.Step("snap")
	snap.Cell, snap.Snapshot, snap.State = "jw-r1-build", "snap", model.Succeeded
	c.runStep(c.wf.Steps[2])
	v := c.run.Step("v1")
	if v.State != model.Failed || !strings.Contains(v.Error, "boom") || v.Snapshot != "snap" {
		t.Fatalf("%+v", v)
	}
	want := "jw-r1-build@snap->jw-r1-v1 --mem 1G --env A=1 --timeout 9"
	if len(f.forks) != 1 || f.forks[0] != want {
		t.Fatalf("forks %q", f.forks)
	}
	if len(f.removed) != 1 || f.removed[0] != "jw-r1-v1" {
		t.Fatalf("fork cell not removed: %v", f.removed)
	}
	// no snapshot taken: the fork fails without calling juno
	f2 := &fakeCells{}
	c = ctlFor(t, f2, "jw-r1-build")
	c.runStep(c.wf.Steps[2])
	if v := c.run.Step("v1"); v.State != model.Failed || !strings.Contains(v.Error, "no snapshot") || len(f2.forks) != 0 {
		t.Fatalf("%+v", v)
	}
}
