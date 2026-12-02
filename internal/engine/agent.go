// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/JunoVM/junoworks/internal/junocode"
	"github.com/JunoVM/junoworks/internal/model"
)

// agentCtl is the live control connection of one agent step.
type agentCtl struct {
	mu  sync.Mutex
	cl  *junocode.Client
	sid string
}

func (a *agentCtl) call(req junocode.Request) (junocode.Reply, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	req.Session = a.sid
	return a.cl.Call(req)
}

func (e *Engine) sock() string {
	if e.jcSock != "" {
		return e.jcSock
	}
	return junocode.SocketPath()
}

// DecideAgent answers one junocode approval request of an agent step.
// decision is approve, reject or always; id may be empty when exactly one
// request is pending.
func (e *Engine) DecideAgent(runID, step, id, actor, decision string) error {
	c, err := e.ctl(runID)
	if err != nil {
		return err
	}
	jd := map[string]string{"approve": "approve", "reject": "deny", "always": "always"}[decision]
	if jd == "" {
		return fmt.Errorf("unknown decision %q", decision)
	}
	c.mu.Lock()
	s := c.run.Step(step)
	ac := c.agents[step]
	if s == nil || s.Kind != model.KindAgent || ac == nil {
		c.mu.Unlock()
		return fmt.Errorf("no running agent step %q", step)
	}
	var ap *model.AgentApproval
	for i := range s.Pending {
		if id == "" || s.Pending[i].ID == id {
			if ap != nil {
				c.mu.Unlock()
				return errors.New("several approvals are pending: name one")
			}
			ap = &s.Pending[i]
		}
	}
	if ap == nil {
		c.mu.Unlock()
		return errors.New("no such pending approval")
	}
	got := *ap
	wf := c.run.Workflow
	c.mu.Unlock()
	if _, err := ac.call(junocode.Request{Op: "agent.approve", Approval: got.ID, Decision: jd}); err != nil {
		return err
	}
	kind := model.AuditApproval
	if jd == "deny" {
		kind = model.AuditRejection
	}
	detail := fmt.Sprintf("%s %s %s: %s (%s)", got.ID, got.Class, got.Tool, got.Summary, jd)
	c.e.audit(model.AuditEntry{Kind: kind, Actor: actor, Run: runID, Workflow: wf, Step: step, Detail: detail})
	c.event("approval", step, fmt.Sprintf("%s %s by %s", got.ID, jd, actor))
	return nil
}

func (c *runCtl) agent(st model.Step) {
	e := c.e
	setEnd := func(state, msg string) {
		c.mutate(st.Name, func(r *model.StepRun) {
			r.State, r.Ended, r.Error, r.Pending = state, time.Now(), msg, nil
		})
	}
	fail := func(msg string) {
		setEnd(model.Failed, msg)
		c.event("step", st.Name, "failed: "+msg)
	}
	if c.ctx.Err() != nil {
		setEnd(c.endState(), "")
		return
	}
	c.mutate(st.Name, func(r *model.StepRun) { r.State, r.Started = model.Running, time.Now() })
	c.event("step", st.Name, "started")

	tpl := c.proj.Agent
	if tpl == nil {
		fail("project has no agent template")
		return
	}
	ctl, err := junocode.Dial(e.sock())
	if err != nil {
		fail("junocode: " + err.Error())
		return
	}
	defer ctl.Close()
	r, err := ctl.Call(junocode.Request{Op: "session.create", Kind: "agent", Cwd: c.proj.Workspace,
		Policy: c.proj.Policy, Approve: tpl.Approve})
	if err != nil || r.Session == nil {
		fail(errText("session.create", err))
		return
	}
	ac := &agentCtl{cl: ctl, sid: r.Session.ID}
	defer func() {
		ac.call(junocode.Request{Op: "session.kill"})
	}()
	c.mu.Lock()
	c.agents[st.Name] = ac
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.agents, st.Name)
		c.mu.Unlock()
	}()
	c.mutate(st.Name, func(s *model.StepRun) { s.Session = ac.sid })
	c.event("step", st.Name, fmt.Sprintf("agent session %s (provider %s)", ac.sid, orNone(tpl.Provider)))

	evc, err := junocode.Dial(e.sock())
	if err != nil {
		fail("junocode: " + err.Error())
		return
	}
	defer evc.Close()
	if _, err := evc.Call(junocode.Request{Op: "events", Session: ac.sid}); err != nil {
		fail(errText("events", err))
		return
	}

	ctx := c.ctx
	if st.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(st.Timeout)*time.Second)
		defer cancel()
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			ac.call(junocode.Request{Op: "agent.cancel"})
			time.Sleep(e.grace)
			evc.Close()
		case <-stop:
		}
	}()

	if _, err := ac.call(junocode.Request{Op: "agent.send", Text: st.Prompt}); err != nil {
		fail(errText("agent.send", err))
		return
	}
	var last int64
	for {
		var ev junocode.Reply
		if err := evc.Read(&ev); err != nil {
			switch {
			case errors.Is(context.Cause(c.ctx), errCancelled) || errors.Is(context.Cause(c.ctx), errInterrupted):
				setEnd(c.endState(), "")
			case ctx.Err() != nil:
				fail("timeout")
			default:
				fail("junocode event stream: " + err.Error())
			}
			return
		}
		if ev.Err != nil {
			fail(ev.Err.Error())
			return
		}
		if ev.SID != ac.sid || !strings.HasPrefix(ev.Event, "agent.") {
			continue
		}
		if ev.Dropped > 0 {
			c.catchUp(st.Name, ac, &last)
		}
		if done, msg := c.agentEvent(st.Name, ev.Event[6:], ev.Data, &last); done {
			switch {
			case c.ctx.Err() != nil:
				setEnd(c.endState(), "")
			case ctx.Err() != nil:
				fail("timeout")
			case msg == "":
				setEnd(model.Succeeded, "")
				c.event("step", st.Name, "succeeded")
			default:
				fail(msg)
			}
			return
		}
	}
}

func errText(op string, err error) string {
	if err == nil {
		return "junocode: " + op + ": no reply"
	}
	return "junocode " + op + ": " + err.Error()
}

// catchUp replays transcript records missed after a dropped-events notice.
func (c *runCtl) catchUp(step string, ac *agentCtl, last *int64) {
	r, err := ac.call(junocode.Request{Op: "agent.transcript", Since: *last})
	if err != nil {
		return
	}
	for _, raw := range r.Records {
		var h struct {
			Kind string `json:"kind"`
			Seq  int64  `json:"seq"`
		}
		if json.Unmarshal(raw, &h) != nil || h.Seq <= *last || h.Kind == "" {
			continue
		}
		c.agentEvent(step, h.Kind, raw, last)
	}
}

// agentEvent stores and publishes one agent event and applies its effect.
// It reports whether the turn ended and, if so, the failure message.
func (c *runCtl) agentEvent(step, kind string, data json.RawMessage, last *int64) (bool, string) {
	var d struct {
		Seq     int64  `json:"seq"`
		ID      string `json:"id"`
		Class   string `json:"class"`
		Tool    string `json:"tool"`
		Summary string `json:"summary"`
		Call    string `json:"call"`
		Decide  string `json:"decision"`
		By      string `json:"by"`
		Reason  string `json:"reason"`
		Text    string `json:"text"`
	}
	json.Unmarshal(data, &d)
	if kind == "thinking" {
		// live indicator only; not part of the stored transcript
		line, _ := json.Marshal(map[string]any{"ts": time.Now().UnixMilli(), "event": kind, "data": json.RawMessage(orObj(data))})
		c.e.publish(Notice{Run: c.run.ID, Type: "agent", Step: step, Data: string(line)})
		return false, ""
	}
	if d.Seq != 0 {
		if d.Seq <= *last {
			return false, ""
		}
		*last = d.Seq
	}
	line, _ := json.Marshal(map[string]any{"ts": time.Now().UnixMilli(), "event": kind, "data": json.RawMessage(orObj(data))})
	c.e.st.AppendTranscript(c.run.ID, step, line)
	c.e.publish(Notice{Run: c.run.ID, Type: "agent", Step: step, Data: string(line)})

	switch kind {
	case "approval":
		c.mutate(step, func(s *model.StepRun) {
			s.Pending = append(s.Pending, model.AgentApproval{ID: d.ID, Class: d.Class, Tool: d.Tool, Summary: d.Summary})
			s.State = model.Waiting
		})
		c.e.audit(model.AuditEntry{Kind: model.AuditAgentRequest, Actor: "agent", Run: c.run.ID, Workflow: c.run.Workflow,
			Step: step, Detail: fmt.Sprintf("%s %s %s: %s", d.ID, d.Class, d.Tool, d.Summary)})
		c.event("approval", step, fmt.Sprintf("agent asks %s: %s %s", d.ID, d.Tool, d.Summary))
	case "decision":
		if d.ID != "" {
			c.mutate(step, func(s *model.StepRun) {
				for i := range s.Pending {
					if s.Pending[i].ID == d.ID {
						s.Pending = append(s.Pending[:i], s.Pending[i+1:]...)
						break
					}
				}
				if len(s.Pending) == 0 && s.State == model.Waiting {
					s.State = model.Running
				}
			})
		}
		if strings.HasPrefix(d.By, "policy:") {
			c.e.audit(model.AuditEntry{Kind: model.AuditAgentDecision, Actor: d.By, Run: c.run.ID,
				Workflow: c.run.Workflow, Step: step, Detail: fmt.Sprintf("%s %s: %s", d.Class, d.Call, d.Decide)})
		}
	case "turn_end":
		if d.Reason == "final" {
			return true, ""
		}
		msg := "turn ended: " + d.Reason
		if d.Text != "" && d.Reason == "error" {
			msg += ": " + d.Text
		}
		return true, msg
	}
	return false, ""
}

func orObj(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("{}")
	}
	return b
}
