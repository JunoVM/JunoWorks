// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

// Package model holds the junoworks data types and the workflow text format.
package model

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,47}$`)
	stepRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)
	idRe   = regexp.MustCompile(`^[0-9a-f]{12}$`)
	secRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// ValidName checks project and workflow names.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// ValidStep checks step names (they become part of cell names).
func ValidStep(s string) bool { return stepRe.MatchString(s) }

// ValidRunID checks run ids.
func ValidRunID(s string) bool { return idRe.MatchString(s) }

// Project is a workspace plus the policy and secret names it may use.
// Secret values are never part of the model.
type Project struct {
	Name      string   `json:"name"`
	Workspace string   `json:"workspace"`
	Policy    string   `json:"policy,omitempty"` // path of a juno policy file
	Secrets   []string `json:"secrets,omitempty"`
	Options   []string `json:"options,omitempty"` // default juno run options, one per entry
	// Agent is the junocode session template used by agent steps.
	Agent *AgentTemplate `json:"agent,omitempty"`
}

// AgentTemplate describes the junocode session an agent step opens.
// Provider and Tools are informational labels kept with the run; the daemon
// owns the real provider choice. Approve maps a tool class to a mode.
type AgentTemplate struct {
	Provider string            `json:"provider,omitempty"`
	Tools    []string          `json:"tools,omitempty"`
	Approve  map[string]string `json:"approve,omitempty"`
}

var tokRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)

// Validate checks a template.
func (a *AgentTemplate) Validate() error {
	if a.Provider != "" && !tokRe.MatchString(a.Provider) {
		return fmt.Errorf("bad agent provider %q", a.Provider)
	}
	if len(a.Tools) > 32 {
		return fmt.Errorf("too many agent tools")
	}
	for _, t := range a.Tools {
		if !tokRe.MatchString(t) {
			return fmt.Errorf("bad agent tool %q", t)
		}
	}
	if len(a.Approve) > 16 {
		return fmt.Errorf("too many approval classes")
	}
	for k, v := range a.Approve {
		vals, ok := approveModes[k]
		if !ok {
			return fmt.Errorf("unknown approval class %q (use run, write, network or spawn)", k)
		}
		if !slices.Contains(vals, v) {
			return fmt.Errorf("approval %s=%s: mode must be one of %s", k, v, strings.Join(vals, ", "))
		}
	}
	return nil
}

// approveModes mirrors the approval classes junocode accepts.
var approveModes = map[string][]string{
	"run":     {"ask", "allow"},
	"write":   {"ask", "allow-workspace"},
	"network": {"ask"},
	"spawn":   {"ask", "allow"},
}

// Validate checks a project.
func (p *Project) Validate() error {
	if !ValidName(p.Name) {
		return fmt.Errorf("bad project name %q (letters, digits, . _ -, up to 48)", p.Name)
	}
	if err := absPath("workspace", p.Workspace); err != nil {
		return err
	}
	if p.Policy != "" {
		if err := absPath("policy", p.Policy); err != nil {
			return err
		}
	}
	for _, s := range p.Secrets {
		if !secRe.MatchString(s) {
			return fmt.Errorf("bad secret name %q", s)
		}
	}
	for _, o := range p.Options {
		if _, err := CheckOption(o, p.Secrets); err != nil {
			return err
		}
	}
	if p.Agent != nil {
		return p.Agent.Validate()
	}
	return nil
}

// Step kinds.
const (
	KindCell     = "cell"
	KindApproval = "approval"
	KindAgent    = "agent"
	KindSnapshot = "snapshot"
	KindFork     = "fork"
)

// Step is one node of a workflow.
type Step struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	After     []string `json:"after,omitempty"`
	Argv      []string `json:"argv,omitempty"`
	Options   []string `json:"options,omitempty"`
	Env       []string `json:"env,omitempty"`
	Timeout   int      `json:"timeout,omitempty"` // seconds, 0 = none
	Artifacts []string `json:"artifacts,omitempty"`
	Message   string   `json:"message,omitempty"` // approval prompt
	Prompt    string   `json:"prompt,omitempty"`  // agent step: the task text
	Of        string   `json:"of,omitempty"`      // snapshot step: the cell step to snapshot
	Tag       string   `json:"tag,omitempty"`     // snapshot step: tag (default: step name)
	From      string   `json:"from,omitempty"`    // fork step: the snapshot step to fork
	Variant   string   `json:"variant,omitempty"` // label shown in the comparison view
}

// MaxPrompt is the longest agent prompt (junocode takes 32 KiB).
const MaxPrompt = 32 << 10

// Workflow is a named DAG of steps; Text is its source file.
type Workflow struct {
	Name        string `json:"name"`
	Project     string `json:"project"`
	Description string `json:"description,omitempty"`
	Steps       []Step `json:"steps"`
	Text        string `json:"text"`
}

// Run and step states.
const (
	Pending     = "pending"
	Queued      = "queued"
	Running     = "running"
	Waiting     = "waiting" // approval step awaiting a human
	Succeeded   = "succeeded"
	Failed      = "failed"
	Skipped     = "skipped"
	Cancelled   = "cancelled"
	Interrupted = "interrupted"
)

// Terminal reports whether a state is final.
func Terminal(s string) bool {
	switch s {
	case Succeeded, Failed, Skipped, Cancelled, Interrupted:
		return true
	}
	return false
}

// StepRun is the execution record of one step.
type StepRun struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	State     string    `json:"state"`
	Exit      int       `json:"exit"`
	Cell      string    `json:"cell,omitempty"`
	Error     string    `json:"error,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	Ended     time.Time `json:"ended,omitzero"`
	Artifacts []string  `json:"artifacts,omitempty"`
	DecidedBy string    `json:"decided_by,omitempty"` // approval: who
	DecidedAt time.Time `json:"decided_at,omitzero"`
	Message   string    `json:"message,omitempty"`
	After     []string  `json:"after,omitempty"`
	LogTrunc  bool      `json:"log_truncated,omitempty"`
	Session   string    `json:"session,omitempty"`  // agent: junocode session id
	Prompt    string    `json:"prompt,omitempty"`   // agent: the task text
	Snapshot  string    `json:"snapshot,omitempty"` // snapshot: tag taken; fork: tag forked
	From      string    `json:"from,omitempty"`     // fork: the snapshot step
	Variant   string    `json:"variant,omitempty"`
	// Pending lists the agent approvals waiting for a human.
	Pending    []AgentApproval `json:"pending,omitempty"`
	Cancelling bool            `json:"-"`
}

// AgentApproval is a junocode approval request waiting for an answer.
type AgentApproval struct {
	ID      string `json:"id"`
	Class   string `json:"class"`
	Tool    string `json:"tool"`
	Summary string `json:"summary"`
}

// Run is one execution of a workflow. Steps are a snapshot of the workflow
// at start, so later edits do not change a run in flight.
type Run struct {
	ID        string    `json:"id"`
	Workflow  string    `json:"workflow"`
	Project   string    `json:"project"`
	State     string    `json:"state"`
	Actor     string    `json:"actor"`
	Created   time.Time `json:"created"`
	Ended     time.Time `json:"ended,omitzero"`
	Steps     []StepRun `json:"steps"`
	CancelBy  string    `json:"cancel_by,omitempty"`
	CancelAt  time.Time `json:"cancel_at,omitzero"`
	Interrupt string    `json:"interrupt,omitempty"`
}

// Step returns the record named name, or nil.
func (r *Run) Step(name string) *StepRun {
	for i := range r.Steps {
		if r.Steps[i].Name == name {
			return &r.Steps[i]
		}
	}
	return nil
}

// Event is one entry of a run's event log.
type Event struct {
	Seq  int       `json:"seq"`
	Time time.Time `json:"time"`
	Type string    `json:"type"` // run, step, approval, cancel, policy
	Step string    `json:"step,omitempty"`
	Msg  string    `json:"msg"`
}

// Audit kinds.
const (
	AuditPolicyDenied  = "policy_denied"
	AuditPolicyAllowed = "policy_allowed"
	AuditApproval      = "approval"
	AuditRejection     = "rejection"
	AuditCancel        = "cancel"
	AuditAgentRequest  = "agent_request"
	AuditAgentDecision = "agent_decision"
	AuditRunStart      = "run_start"
	AuditRunEnd        = "run_end"
	AuditUserRename    = "user_rename"
	AuditUserDisable   = "user_disable"
	AuditUserEnable    = "user_enable"
	AuditUserReset     = "user_token_reset"
)

// AuditEntry records one decision: who, what, when.
type AuditEntry struct {
	Time     time.Time `json:"time"`
	Kind     string    `json:"kind"`
	Actor    string    `json:"actor"`
	Run      string    `json:"run,omitempty"`
	Workflow string    `json:"workflow,omitempty"`
	Step     string    `json:"step,omitempty"`
	Detail   string    `json:"detail,omitempty"`
}
