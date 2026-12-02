// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

// Package supervisor runs one junocode daemon per tenant and restarts it
// when it dies.
package supervisor

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Supervisor owns the daemons it started and no other process.
type Supervisor struct {
	Bin     string        // junocode binary
	Grace   time.Duration // SIGTERM to SIGKILL (default 5s)
	MinWait time.Duration // first restart delay (default 1s)
	MaxWait time.Duration // restart delay cap (default 30s)

	mu    sync.Mutex
	units []*unit
	down  bool
	wg    sync.WaitGroup
}

type unit struct {
	name string
	env  []string
	stop chan struct{}

	mu  sync.Mutex
	cmd *exec.Cmd
}

// SocketPath is where the daemon of a tenant under base listens.
func SocketPath(base string) string { return filepath.Join(base, "run", "junocode", "sock") }

// Start launches the daemon of one tenant; its sockets and XDG dirs stay
// inside base. env is the base environment (XDG_* entries are replaced).
func (s *Supervisor) Start(name, base string, env []string) (string, error) {
	sock := SocketPath(base)
	if len(sock) >= 100 {
		return "", fmt.Errorf("supervisor: socket path too long for %s", name)
	}
	var e []string
	for _, kv := range env {
		if len(kv) < 4 || kv[:4] != "XDG_" {
			e = append(e, kv)
		}
	}
	for k, d := range map[string]string{"XDG_RUNTIME_DIR": "run", "XDG_DATA_HOME": "data",
		"XDG_STATE_HOME": "state", "XDG_CONFIG_HOME": "config", "XDG_CACHE_HOME": "cache"} {
		p := filepath.Join(base, d)
		if k != "XDG_RUNTIME_DIR" {
			p = filepath.Join(base, "juno", d)
		}
		if err := os.MkdirAll(p, 0o700); err != nil {
			return "", err
		}
		e = append(e, k+"="+p)
	}
	u := &unit{name: name, env: e, stop: make(chan struct{})}
	s.mu.Lock()
	if s.down {
		s.mu.Unlock()
		return "", fmt.Errorf("supervisor: stopped")
	}
	s.units = append(s.units, u)
	s.wg.Add(1)
	s.mu.Unlock()
	go s.loop(u)
	return sock, nil
}

func (s *Supervisor) loop(u *unit) {
	defer s.wg.Done()
	minw, maxw := s.MinWait, s.MaxWait
	if minw == 0 {
		minw = time.Second
	}
	if maxw == 0 {
		maxw = 30 * time.Second
	}
	wait := minw
	for {
		cmd := exec.Command(s.Bin)
		cmd.Env = u.env
		start := time.Now()
		u.mu.Lock()
		select {
		case <-u.stop:
			u.mu.Unlock()
			return
		default:
		}
		err := cmd.Start()
		if err == nil {
			u.cmd = cmd
		}
		u.mu.Unlock()
		if err != nil {
			log.Printf("junocode[%s]: start: %v", u.name, err)
		} else {
			err = cmd.Wait()
			u.mu.Lock()
			u.cmd = nil
			u.mu.Unlock()
			select {
			case <-u.stop:
				return
			default:
			}
			log.Printf("junocode[%s]: exited: %v", u.name, err)
		}
		if time.Since(start) > maxw {
			wait = minw
		}
		select {
		case <-u.stop:
			return
		case <-time.After(wait):
		}
		if wait *= 2; wait > maxw {
			wait = maxw
		}
	}
}

// Stop ends every daemon it started: SIGTERM, then SIGKILL after Grace.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	if s.down {
		s.mu.Unlock()
		return
	}
	s.down = true
	units := s.units
	s.mu.Unlock()
	g := s.Grace
	if g == 0 {
		g = 5 * time.Second
	}
	for _, u := range units {
		u.mu.Lock()
		close(u.stop)
		if u.cmd != nil {
			u.cmd.Process.Signal(syscall.SIGTERM)
		}
		u.mu.Unlock()
	}
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(g):
		for _, u := range units {
			u.mu.Lock()
			if u.cmd != nil {
				u.cmd.Process.Kill()
			}
			u.mu.Unlock()
		}
		<-done
	}
}

// PID reports the running daemon of the tenant started under base, or 0.
func (s *Supervisor) PID(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.units {
		if u.name == name {
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.cmd != nil && u.cmd.Process != nil {
				return u.cmd.Process.Pid
			}
		}
	}
	return 0
}
