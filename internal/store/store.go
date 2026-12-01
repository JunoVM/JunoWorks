// Copyright 2026, Dario Casalinuovo. All rights reserved.

// Package store persists junoworks state behind the Store interface. The
// shipped implementation keeps JSON files; a SQLite backend can implement the
// same interface later.
package store

import (
	"errors"

	"juno.local/junoworks/internal/model"
)

// ErrNotFound is returned for a missing object.
var ErrNotFound = errors.New("not found")

// Store is everything the engine and the web layer need to persist.
type Store interface {
	Projects() ([]model.Project, error)
	Project(name string) (model.Project, error)
	PutProject(p model.Project) error
	DeleteProject(name string) error

	Workflows() ([]model.Workflow, error)
	Workflow(name string) (model.Workflow, error)
	PutWorkflow(w model.Workflow) error
	DeleteWorkflow(name string) error

	// PutRun replaces a run record atomically.
	PutRun(r model.Run) error
	Run(id string) (model.Run, error)
	Runs() ([]model.Run, error) // newest first

	AppendEvent(runID string, e model.Event) (model.Event, error) // assigns Seq
	Events(runID string) ([]model.Event, error)

	// Step logs: Append during the run, Set replaces the whole log.
	AppendLog(runID, step string, data []byte) error
	SetLog(runID, step string, data []byte) error
	Log(runID, step string) ([]byte, error)

	// Agent transcripts: one JSON line per junocode event of an agent step.
	AppendTranscript(runID, step string, line []byte) error
	Transcript(runID, step string) ([]byte, error)

	// ArtifactDir returns (creating it) the directory that holds the
	// artifacts of one step.
	ArtifactDir(runID, step string) (string, error)

	AppendAudit(e model.AuditEntry) error
	Audit() ([]model.AuditEntry, error) // oldest first
}
