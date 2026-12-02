// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/JunoVM/JunoVM/go"
	"github.com/JunoVM/junoworks/internal/model"
)

// cellAPI is the part of juno the engine drives; tests substitute a fake.
type cellAPI interface {
	Start(ctx context.Context, s junogo.Spec) (junogo.Started, error)
	Remove(ctx context.Context, name string, force bool) error
	Snapshot(ctx context.Context, name, tag string) (junogo.SnapshotInfo, error)
	Fork(ctx context.Context, name, tag string, s junogo.Spec) (junogo.Started, error)
}

// keeps reports whether a snapshot step takes its snapshot from the cell of
// step name, so the cell must outlive the step.
func (c *runCtl) keeps(name string) bool {
	for _, s := range c.wf.Steps {
		if s.Kind == model.KindSnapshot && s.Of == name {
			return true
		}
	}
	return false
}

// removeKept removes the cells that were kept for snapshots, and with them
// their snapshots.
func (c *runCtl) removeKept() {
	c.mu.Lock()
	var names []string
	for _, s := range c.wf.Steps {
		if c.keeps(s.Name) {
			if r := c.run.Step(s.Name); r != nil && r.Cell != "" {
				names = append(names, r.Cell)
			}
		}
	}
	c.mu.Unlock()
	for _, n := range names {
		rc, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		c.e.cells.Remove(rc, n, true)
		cancel()
	}
}

// snapshot freezes the (stopped) cell of the step named by Of.
func (c *runCtl) snapshot(st model.Step) {
	tag := st.Tag
	if tag == "" {
		tag = st.Name
	}
	fail := func(msg string) {
		c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended, r.Error = model.Failed, time.Now(), msg })
		c.event("step", st.Name, "failed: "+msg)
	}
	if c.ctx.Err() != nil {
		c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended = c.endState(), time.Now() })
		return
	}
	c.mu.Lock()
	src := c.run.Step(st.Of).Cell
	c.mu.Unlock()
	if src == "" {
		fail("step " + st.Of + " left no cell to snapshot")
		return
	}
	c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Started, r.Cell, r.Snapshot = model.Running, time.Now(), src, tag })
	c.event("step", st.Name, "started")
	ctx, cancel := context.WithTimeout(c.ctx, 120*time.Second)
	defer cancel()
	si, err := c.e.cells.Snapshot(ctx, src, tag)
	switch {
	case c.ctx.Err() != nil:
		c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended = c.endState(), time.Now() })
	case err != nil:
		fail("snapshot: " + err.Error())
	default:
		c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended = model.Succeeded, time.Now() })
		c.event("step", st.Name, fmt.Sprintf("snapshot %s of %s taken (%d bytes)", tag, src, si.Size))
	}
}

// forkSource finds the cell and tag a fork step starts from.
func (c *runCtl) forkSource(st model.Step) (cell, tag string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.run.Step(st.From)
	if r == nil || r.Cell == "" || r.Snapshot == "" {
		return "", "", errors.New("step " + st.From + " took no snapshot")
	}
	return r.Cell, r.Snapshot, nil
}

// forkOptions are the juno options of a forked cell: the parent's preset,
// workspace and policy apply, so only the step's own settings are added.
func forkOptions(st model.Step) []string {
	var o []string
	for _, x := range st.Options {
		if w, err := model.SplitArgs(x); err == nil {
			o = append(o, w...)
		}
	}
	for _, v := range st.Env {
		o = append(o, "--env", v)
	}
	if st.Timeout > 0 {
		o = append(o, "--timeout", strconv.Itoa(st.Timeout))
	}
	return o
}
