// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JunoVM/JunoVM/go"
	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
)

type runCtl struct {
	e      *Engine
	ctx    context.Context
	cancel context.CancelCauseFunc
	wf     model.Workflow
	proj   model.Project
	done   chan struct{}

	mu   sync.Mutex
	run  model.Run
	appr map[string]chan bool

	agents map[string]*agentCtl
}

func (c *runCtl) event(typ, step, msg string) {
	c.e.st.AppendEvent(c.run.ID, model.Event{Type: typ, Step: step, Msg: msg})
	c.e.publish(Notice{Run: c.run.ID, Type: "event", Step: step, Data: msg})
}

// mutate changes one step under the lock, persists and publishes it.
func (c *runCtl) mutate(name string, f func(s *model.StepRun)) {
	c.mu.Lock()
	s := c.run.Step(name)
	f(s)
	st := *s
	c.e.st.PutRun(c.run)
	c.mu.Unlock()
	c.e.publish(Notice{Run: c.run.ID, Type: "step", Step: name, State: st.State, Data: st.Error})
}

func (c *runCtl) stepState(name string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.run.Step(name).State
}

func (c *runCtl) endState() string {
	if errors.Is(context.Cause(c.ctx), errInterrupted) {
		return model.Interrupted
	}
	return model.Cancelled
}

func (c *runCtl) loop() {
	defer close(c.done)
	defer c.e.drop(c.run.ID)
	fin := make(chan string)
	inflight := 0
	for {
		if c.ctx.Err() != nil {
			for _, s := range c.wf.Steps {
				if c.stepState(s.Name) == model.Pending {
					c.mutate(s.Name, func(r *model.StepRun) { r.State, r.Ended = c.endState(), time.Now() })
				}
			}
		}
		for changed := true; changed; {
			changed = false
			for _, s := range c.wf.Steps {
				if c.stepState(s.Name) != model.Pending {
					continue
				}
				ready, dead := true, ""
				for _, a := range s.After {
					switch st := c.stepState(a); {
					case st == model.Succeeded:
					case model.Terminal(st):
						dead = a
					default:
						ready = false
					}
				}
				switch {
				case dead != "":
					c.mutate(s.Name, func(r *model.StepRun) {
						r.State, r.Ended, r.Error = model.Skipped, time.Now(), "step "+dead+" did not succeed"
					})
					changed = true
				case ready:
					c.mutate(s.Name, func(r *model.StepRun) { r.State = model.Queued })
					inflight++
					go func(st model.Step) {
						c.runStep(st)
						fin <- st.Name
					}(s)
				}
			}
		}
		if inflight == 0 {
			break
		}
		<-fin
		inflight--
	}
	c.finish()
}

func (c *runCtl) finish() {
	c.removeKept()
	c.mu.Lock()
	state := model.Succeeded
	for _, s := range c.run.Steps {
		switch s.State {
		case model.Succeeded:
		case model.Cancelled, model.Interrupted:
			state = s.State
		default:
			if state == model.Succeeded {
				state = model.Failed
			}
		}
	}
	c.run.State, c.run.Ended = state, time.Now()
	if state == model.Interrupted {
		c.run.Interrupt = "server stopped"
	}
	c.e.st.PutRun(c.run)
	r := c.run
	c.mu.Unlock()
	c.event("run", "", "finished: "+state)
	c.e.audit(model.AuditEntry{Kind: model.AuditRunEnd, Actor: "system", Run: r.ID, Workflow: r.Workflow, Detail: state})
	c.e.publish(Notice{Run: r.ID, Type: "run", State: state})
	c.e.publish(Notice{Run: r.ID, Type: "done", State: state})
}

func (c *runCtl) runStep(st model.Step) {
	if st.Kind == model.KindApproval {
		c.approval(st)
		return
	}
	if st.Kind == model.KindAgent {
		c.agent(st)
		return
	}
	if st.Kind == model.KindSnapshot {
		c.snapshot(st)
		return
	}
	c.cell(st)
}

func (c *runCtl) approval(st model.Step) {
	ch := make(chan bool, 1)
	c.mu.Lock()
	c.appr[st.Name] = ch
	c.mu.Unlock()
	c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Started = model.Waiting, time.Now() })
	c.event("approval", st.Name, "waiting for approval")
	select {
	case ok := <-ch:
		c.mutate(st.Name, func(r *model.StepRun) {
			r.Ended = time.Now()
			if ok {
				r.State = model.Succeeded
			} else {
				r.State, r.Error = model.Failed, "rejected by "+r.DecidedBy
			}
		})
	case <-c.ctx.Done():
		c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended = c.endState(), time.Now() })
	}
}

// options builds the juno run options of a step: the agent preset bound to the
// workspace, the project policy, then the project and step options.
func (c *runCtl) options(st model.Step) ([]string, error) {
	o := []string{"--preset", "agent", "--mem-fallback", "rlimit", "--workspace", c.proj.Workspace}
	if c.proj.Policy != "" {
		o = append(o, "--policy", c.proj.Policy)
	}
	for _, list := range [][]string{c.proj.Options, st.Options} {
		for _, x := range list {
			w, err := model.CheckOption(x, c.proj.Secrets)
			if err != nil {
				return nil, err
			}
			o = append(o, w...)
		}
	}
	for _, v := range st.Env {
		o = append(o, "--env", v)
	}
	if st.Timeout > 0 {
		o = append(o, "--timeout", strconv.Itoa(st.Timeout))
	}
	return o, nil
}

func (c *runCtl) cell(st model.Step) {
	e := c.e
	name := CellName(c.run.ID, st.Name)
	select {
	case e.sem <- struct{}{}:
		defer func() { <-e.sem }()
	case <-c.ctx.Done():
		c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended = c.endState(), time.Now() })
		return
	}
	if c.ctx.Err() != nil {
		c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended = c.endState(), time.Now() })
		return
	}
	c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Started, r.Cell = model.Running, time.Now(), name })
	c.event("step", st.Name, "started")

	fail := func(msg string) {
		c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended, r.Error = model.Failed, time.Now(), msg })
		c.event("step", st.Name, "failed: "+msg)
	}
	var opts []string
	var err error
	if st.Kind != model.KindFork {
		if opts, err = c.options(st); err != nil {
			fail(err.Error())
			return
		}
	}
	// The cell is removed, whatever happens below, unless a snapshot step
	// needs it: that one stays (stopped) until the run ends.
	keep := false
	defer func() {
		if keep {
			return
		}
		rc, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		e.cells.Remove(rc, name, true)
	}()
	sctx, scancel := context.WithTimeout(c.ctx, 60*time.Second)
	if st.Kind == model.KindFork {
		src, tag, ferr := c.forkSource(st)
		if ferr != nil {
			scancel()
			fail(ferr.Error())
			return
		}
		c.mutate(st.Name, func(r *model.StepRun) { r.Snapshot = tag })
		// juno allows one snapshot operation per source cell at a time
		e.forkMu.Lock()
		_, err = e.cells.Fork(sctx, src, tag, junogo.Spec{Name: name, Options: forkOptions(st), Command: st.Argv})
		e.forkMu.Unlock()
	} else {
		_, err = e.cells.Start(sctx, junogo.Spec{Name: name, Options: opts, Command: st.Argv})
	}
	scancel()
	if err != nil {
		if c.ctx.Err() != nil {
			c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Ended = c.endState(), time.Now() })
			return
		}
		var je *junogo.Error
		if errors.As(err, &je) && je.Code == "POLICY_DENIED" {
			e.audit(model.AuditEntry{Kind: model.AuditPolicyDenied, Actor: "juno", Run: c.run.ID,
				Workflow: c.run.Workflow, Step: st.Name, Detail: je.Msg + " (policy " + orNone(c.proj.Policy) + ")"})
			c.event("policy", st.Name, "denied: "+je.Msg)
			fail("policy denied: " + je.Msg)
			return
		}
		fail("start: " + err.Error())
		return
	}
	e.audit(model.AuditEntry{Kind: model.AuditPolicyAllowed, Actor: "juno", Run: c.run.ID,
		Workflow: c.run.Workflow, Step: st.Name, Detail: "start allowed under policy " + orNone(c.proj.Policy)})

	subCtx, subCancel := context.WithCancel(context.Background())
	defer subCancel()
	subDone := make(chan struct{})
	go c.follow(subCtx, st.Name, name, subDone)

	limit := time.Duration(st.Timeout)*time.Second + e.grace + 15*time.Second
	var timer <-chan time.Time
	if st.Timeout > 0 {
		t := time.NewTimer(limit)
		defer t.Stop()
		timer = t.C
	}
	stopped := ""
	select {
	case <-subDone:
		waitEnded(c.ctx, name)
	case <-c.ctx.Done():
		stopped = "cancel"
	case <-timer:
		stopped = "timeout"
	}
	if stopped != "" {
		gctx, gc := context.WithTimeout(context.Background(), 30*time.Second)
		if cl, err := junogo.DialContext(gctx, name); err == nil {
			cl.Stop(gctx, e.grace)
		}
		gc()
		select {
		case <-subDone:
		case <-time.After(5 * time.Second):
		}
		waitEnded(context.Background(), name)
	}
	exit, serr := e.exitStatus(name)
	logb := e.cellLog(name)
	trunc := false
	if len(logb) > store.MaxLog {
		logb, trunc = logb[:store.MaxLog], true
	}
	if logb != nil {
		e.st.SetLog(c.run.ID, st.Name, logb)
	}
	var arts []string
	if stopped == "" || stopped == "timeout" {
		var aerr error
		arts, aerr = c.collect(st)
		if aerr != nil {
			c.event("step", st.Name, "artifacts: "+aerr.Error())
		}
	}
	c.mutate(st.Name, func(r *model.StepRun) {
		r.Ended, r.Exit, r.Artifacts, r.LogTrunc = time.Now(), exit, arts, trunc
		switch {
		case stopped == "cancel":
			r.State = c.endState()
		case stopped == "timeout":
			r.State, r.Error = model.Failed, "timed out"
		case serr != nil:
			r.State, r.Error = model.Failed, serr.Error()
		case exit == 124:
			r.State, r.Error = model.Failed, "timed out"
		case exit != 0:
			r.State, r.Error = model.Failed, fmt.Sprintf("exit status %d", exit)
		default:
			r.State = model.Succeeded
		}
	})
	keep = c.keeps(st.Name) && c.stepState(st.Name) == model.Succeeded
	c.event("step", st.Name, c.stepState(st.Name))
}

func orNone(p string) string {
	if p == "" {
		return "none"
	}
	return p
}

// follow streams the cell's events: log lines go to the store and to SSE
// subscribers, policy denials to the audit trail. It closes done when the
// stream ends or the cell has no supervisor.
func (c *runCtl) follow(ctx context.Context, step, cell string, done chan struct{}) {
	defer close(done)
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	cl, err := junogo.DialContext(dctx, cell)
	cancel()
	if err != nil {
		return
	}
	ch, err := cl.Subscribe(ctx, junogo.WithLog())
	if err != nil {
		return
	}
	for ev := range ch {
		switch ev.Type {
		case "log":
			c.e.st.AppendLog(c.run.ID, step, []byte(ev.Data))
			c.e.publish(Notice{Run: c.run.ID, Type: "log", Step: step, Data: ev.Data})
		case "policy_denied":
			c.e.audit(model.AuditEntry{Kind: model.AuditPolicyDenied, Actor: "juno", Run: c.run.ID,
				Workflow: c.run.Workflow, Step: step, Detail: "op " + string(ev.Raw)})
		case "oom":
			c.event("step", step, fmt.Sprintf("out of memory kills: %d", ev.Count))
		}
	}
}

// waitEnded returns once the cell has no live supervisor.
func waitEnded(ctx context.Context, name string) {
	for {
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		cl, err := junogo.DialContext(dctx, name)
		cancel()
		if err != nil {
			return
		}
		_ = cl
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// exitStatus reads the last exit of a finished cell from `juno status`.
func (e *Engine) exitStatus(name string) (int, error) {
	var out []byte
	var err error
	for i := 0; i < 50; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		c := exec.CommandContext(ctx, e.bin, "status", name)
		c.Env = e.env
		out, err = c.Output()
		cancel()
		if err == nil && strings.Contains(string(out), "exit=") && !strings.Contains(string(out), "state=running") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, l := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(l, "exit="); ok {
			n, perr := strconv.Atoi(strings.TrimSpace(v))
			if perr == nil {
				return n, nil
			}
		}
	}
	return -1, fmt.Errorf("no exit status for cell %s", name)
}

// cellLog reads the finished cell's whole log through `juno logs`.
func (e *Engine) cellLog(name string) []byte {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.bin, "logs", name)
	cmd.Env = e.env
	p, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(p, store.MaxLog+1))
	io.Copy(io.Discard, p)
	cmd.Wait()
	return b
}
