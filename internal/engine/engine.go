// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

// Package engine runs workflows: it schedules steps of a run as a DAG and
// executes each cell step as a juno named cell through junogo.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/JunoVM/JunoVM/go"
	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
)

// Config configures an Engine.
type Config struct {
	Store        store.Store
	JunoBin      string        // empty: $JUNO_BIN, then juno from PATH
	MaxParallel  int           // concurrent cell steps over all runs (default 4)
	Grace        time.Duration // stop grace for a cancelled cell (default 3s)
	JunocodeSock string        // junocode socket for agent steps (default: the user's daemon)
	Env          []string      // environment of every juno child (default: ours)
}

// Notice is a live update for SSE subscribers.
type Notice struct {
	Run   string `json:"run"`
	Type  string `json:"type"` // run, step, log, event, done
	Step  string `json:"step,omitempty"`
	State string `json:"state,omitempty"`
	Data  string `json:"data,omitempty"`
}

var (
	errCancelled   = errors.New("cancelled")
	errInterrupted = errors.New("interrupted")
)

// Engine owns the active runs.
type Engine struct {
	st     store.Store
	juno   *junogo.Juno
	cells  cellAPI
	forkMu sync.Mutex
	bin    string
	sem    chan struct{}
	grace  time.Duration
	jcSock string
	env    []string

	mu   sync.Mutex
	runs map[string]*runCtl
	subs map[string]map[chan Notice]struct{}
	wg   sync.WaitGroup
	down bool
}

// New returns an Engine; call Recover before accepting runs.
func New(c Config) *Engine {
	n := c.MaxParallel
	if n <= 0 {
		n = 4
	}
	g := c.Grace
	if g <= 0 {
		g = 3 * time.Second
	}
	bin := c.JunoBin
	if bin == "" {
		bin = os.Getenv("JUNO_BIN")
	}
	if bin == "" {
		bin = "juno"
	}
	j := &junogo.Juno{Bin: bin, Env: c.Env}
	return &Engine{jcSock: c.JunocodeSock, env: c.Env, st: c.Store, juno: j, cells: j, bin: bin, sem: make(chan struct{}, n),
		grace: g, runs: map[string]*runCtl{}, subs: map[string]map[chan Notice]struct{}{}}
}

// Subscribe returns a channel of live notices for a run and a cancel func.
func (e *Engine) Subscribe(runID string) (<-chan Notice, func()) {
	ch := make(chan Notice, 256)
	e.mu.Lock()
	if e.subs[runID] == nil {
		e.subs[runID] = map[chan Notice]struct{}{}
	}
	e.subs[runID][ch] = struct{}{}
	e.mu.Unlock()
	return ch, func() {
		e.mu.Lock()
		delete(e.subs[runID], ch)
		e.mu.Unlock()
	}
}

func (e *Engine) publish(n Notice) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.subs[n.Run] {
		select {
		case ch <- n:
		default: // a slow browser loses updates, never blocks a run
		}
	}
}

// Active reports whether a run is executing in this process.
func (e *Engine) Active(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs[id] != nil
}

func newID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// CellName is the juno cell of a step.
func CellName(runID, step string) string { return "jw-" + runID + "-" + step }

// Start begins a run of workflow name on behalf of actor.
func (e *Engine) Start(workflow, actor string) (model.Run, error) {
	wf, err := e.st.Workflow(workflow)
	if err != nil {
		return model.Run{}, err
	}
	return e.begin(wf, actor)
}

// StartPrompt runs a one-step agent workflow built from a typed prompt.
func (e *Engine) StartPrompt(project, prompt, actor string) (model.Run, error) {
	if strings.TrimSpace(prompt) == "" {
		return model.Run{}, errors.New("empty prompt")
	}
	if len(prompt) > model.MaxPrompt {
		return model.Run{}, errors.New("prompt too long")
	}
	wf := model.Workflow{Name: "prompt", Project: project,
		Steps: []model.Step{{Name: "agent", Kind: model.KindAgent, Prompt: prompt}}}
	if err := wf.Validate(); err != nil {
		return model.Run{}, err
	}
	return e.begin(wf, actor)
}

func (e *Engine) begin(wf model.Workflow, actor string) (model.Run, error) {
	proj, err := e.st.Project(wf.Project)
	if err != nil {
		return model.Run{}, fmt.Errorf("project %q: %w", wf.Project, err)
	}
	if st, err := os.Stat(proj.Workspace); err != nil || !st.IsDir() {
		return model.Run{}, fmt.Errorf("workspace %s is not a directory", proj.Workspace)
	}
	for _, s := range wf.Steps {
		if s.Kind == model.KindAgent && proj.Agent == nil {
			return model.Run{}, fmt.Errorf("step %s: project %q has no agent template", s.Name, proj.Name)
		}
		for _, o := range s.Options {
			if _, err := model.CheckOption(o, proj.Secrets); err != nil {
				return model.Run{}, fmt.Errorf("step %s: %v", s.Name, err)
			}
		}
	}
	r := model.Run{ID: newID(), Workflow: wf.Name, Project: wf.Project, State: model.Running,
		Actor: actor, Created: time.Now()}
	for _, s := range wf.Steps {
		r.Steps = append(r.Steps, model.StepRun{Name: s.Name, Kind: s.Kind, State: model.Pending,
			After: s.After, Message: s.Message, Prompt: s.Prompt, From: s.From, Variant: s.Variant})
	}
	e.mu.Lock()
	if e.down {
		e.mu.Unlock()
		return model.Run{}, errors.New("server is shutting down")
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	own := r
	own.Steps = append([]model.StepRun(nil), r.Steps...) // the caller's copy must not alias the live one
	c := &runCtl{e: e, run: own, wf: wf, proj: proj, ctx: ctx, cancel: cancel,
		appr: map[string]chan bool{}, agents: map[string]*agentCtl{}, done: make(chan struct{})}
	e.runs[r.ID] = c
	e.wg.Add(1)
	e.mu.Unlock()
	if err := e.st.PutRun(r); err != nil {
		e.drop(r.ID)
		e.wg.Done()
		return model.Run{}, err
	}
	e.audit(model.AuditEntry{Kind: model.AuditRunStart, Actor: actor, Run: r.ID, Workflow: wf.Name,
		Detail: "project " + wf.Project})
	c.event("run", "", "started by "+actor)
	go func() {
		defer e.wg.Done()
		c.loop()
	}()
	return r, nil
}

func (e *Engine) drop(id string) {
	e.mu.Lock()
	delete(e.runs, id)
	e.mu.Unlock()
}

func (e *Engine) audit(a model.AuditEntry) {
	e.st.AppendAudit(a)
}

func (e *Engine) ctl(id string) (*runCtl, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.runs[id]
	if c == nil {
		return nil, errors.New("run is not active")
	}
	return c, nil
}

// Cancel stops a run: running cells are stopped and removed.
func (e *Engine) Cancel(id, actor string) error {
	c, err := e.ctl(id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.run.CancelBy != "" {
		c.mu.Unlock()
		return nil
	}
	c.run.CancelBy, c.run.CancelAt = actor, time.Now()
	wf := c.run.Workflow
	c.mu.Unlock()
	e.audit(model.AuditEntry{Kind: model.AuditCancel, Actor: actor, Run: id, Workflow: wf})
	c.event("cancel", "", "cancelled by "+actor)
	c.cancel(errCancelled)
	return nil
}

// Decide approves or rejects a waiting approval step.
func (e *Engine) Decide(id, step, actor string, approve bool) error {
	c, err := e.ctl(id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	s := c.run.Step(step)
	if s == nil || s.Kind != model.KindApproval {
		c.mu.Unlock()
		return fmt.Errorf("no approval step %q", step)
	}
	if s.State != model.Waiting || s.DecidedBy != "" {
		c.mu.Unlock()
		return fmt.Errorf("step %q is not waiting for approval", step)
	}
	s.DecidedBy, s.DecidedAt = actor, time.Now()
	ch := c.appr[step]
	wf := c.run.Workflow
	c.mu.Unlock()
	kind, word := model.AuditApproval, "approved"
	if !approve {
		kind, word = model.AuditRejection, "rejected"
	}
	e.audit(model.AuditEntry{Kind: kind, Actor: actor, Run: id, Workflow: wf, Step: step})
	c.event("approval", step, word+" by "+actor)
	ch <- approve
	return nil
}

// Shutdown interrupts every active run, removes their cells and waits.
func (e *Engine) Shutdown(timeout time.Duration) {
	e.mu.Lock()
	e.down = true
	var all []*runCtl
	for _, c := range e.runs {
		all = append(all, c)
	}
	e.mu.Unlock()
	for _, c := range all {
		c.cancel(errInterrupted)
	}
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// Recover marks runs left in progress by a dead server as interrupted and
// removes their cells.
func (e *Engine) Recover() error {
	runs, err := e.st.Runs()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cells, _ := e.juno.List(ctx)
	for _, r := range runs {
		if model.Terminal(r.State) {
			continue
		}
		now := time.Now()
		for i := range r.Steps {
			s := &r.Steps[i]
			if s.Cell != "" {
				e.juno.Remove(ctx, s.Cell, true)
			}
			if !model.Terminal(s.State) {
				s.State, s.Ended = model.Interrupted, now
				s.Error = "server restarted"
			}
		}
		for _, c := range cells {
			if strings.HasPrefix(c.Name, "jw-"+r.ID+"-") {
				e.juno.Remove(ctx, c.Name, true)
			}
		}
		r.State, r.Ended, r.Interrupt = model.Interrupted, now, "server restarted"
		if err := e.st.PutRun(r); err != nil {
			return err
		}
		e.st.AppendEvent(r.ID, model.Event{Type: "run", Msg: "interrupted: server restarted"})
		e.audit(model.AuditEntry{Kind: model.AuditRunEnd, Actor: "system", Run: r.ID, Workflow: r.Workflow,
			Detail: "interrupted: server restarted"})
	}
	return nil
}
