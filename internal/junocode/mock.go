// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package junocode

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Mock is an in-process fake of the junocode socket for tests. Each
// agent.send plays a short turn: a tool call that needs approval Approvals
// times, then a final answer. It speaks the same frames as the daemon.
type Mock struct {
	Path      string
	Approvals int  // approval requests per turn (default 1)
	Fail      bool // end the turn with an error instead of an answer

	ln   net.Listener
	mu   sync.Mutex
	sess map[string]*mockSess
	// Created holds the session.create requests received.
	Created []Request
	// Reasoning, when set, makes each turn emit thinking and reasoning
	// events with this text before the assistant reply.
	Reasoning string
	// Answers holds the agent.approve requests received.
	Answers []Request
	n       int
}

type mockSess struct {
	id      string
	subs    []chan []byte
	pend    map[string]chan string
	records []json.RawMessage
	seq     int
	busy    bool
	cancel  chan struct{}
}

// NewMock listens on a socket inside dir.
func NewMock(dir string) (*Mock, error) {
	p := filepath.Join(dir, "jc.sock")
	os.Remove(p)
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	m := &Mock{Path: p, Approvals: 1, ln: ln, sess: map[string]*mockSess{}}
	go m.accept()
	return m, nil
}

// Close stops the mock.
func (m *Mock) Close() { m.ln.Close() }

func (m *Mock) accept() {
	for {
		c, err := m.ln.Accept()
		if err != nil {
			return
		}
		go m.serve(c)
	}
}

type mconn struct {
	c  net.Conn
	mu sync.Mutex
}

func (c *mconn) send(v any) error {
	b, _ := json.Marshal(v)
	return c.raw(b)
}

func (c *mconn) raw(b []byte) error {
	buf := make([]byte, 4+len(b))
	binary.NativeEndian.PutUint32(buf, uint32(len(b)))
	copy(buf[4:], b)
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.c.Write(buf)
	return err
}

func (c *mconn) read(v any) error {
	var h [4]byte
	if _, err := io.ReadFull(c.c, h[:]); err != nil {
		return err
	}
	b := make([]byte, binary.NativeEndian.Uint32(h[:]))
	if _, err := io.ReadFull(c.c, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

type errm map[string]string

func (m *Mock) serve(nc net.Conn) {
	c := &mconn{c: nc}
	defer nc.Close()
	var hello struct{ V int }
	if c.read(&hello) != nil || hello.V != 1 {
		return
	}
	c.send(map[string]any{"ok": true, "v": 1, "caps": []string{"session", "events", "agent"}})
	for {
		var req Request
		if c.read(&req) != nil {
			return
		}
		fail := func(code, msg string) {
			c.send(map[string]any{"id": req.ID, "err": errm{"code": code, "msg": msg}})
		}
		ok := func(x map[string]any) {
			x["id"], x["ok"] = req.ID, true
			c.send(x)
		}
		switch req.Op {
		case "session.create":
			if req.Kind != "agent" || req.Cwd == "" {
				fail("EINVAL", "bad create")
				continue
			}
			m.mu.Lock()
			m.n++
			id := fmt.Sprintf("mock%04d", m.n)
			m.sess[id] = &mockSess{id: id, pend: map[string]chan string{}, cancel: make(chan struct{}, 1)}
			m.Created = append(m.Created, req)
			m.mu.Unlock()
			ok(map[string]any{"session": Info{ID: id, State: "running"}})
		case "session.kill":
			ok(map[string]any{})
		case "events":
			s := m.get(req.Session)
			if s == nil {
				fail("NO_SESSION", "no such session")
				continue
			}
			ch := make(chan []byte, 64)
			m.mu.Lock()
			s.subs = append(s.subs, ch)
			m.mu.Unlock()
			ok(map[string]any{"stream": "events"})
			for b := range ch {
				if c.raw(b) != nil {
					return
				}
			}
			return
		case "agent.send":
			s := m.get(req.Session)
			switch {
			case s == nil:
				fail("NO_SESSION", "no such session")
			case req.Text == "":
				fail("EINVAL", "empty text")
			default:
				m.mu.Lock()
				busy := s.busy
				s.busy = true
				m.mu.Unlock()
				if busy {
					fail("EBUSY", "agent: a turn is running")
					continue
				}
				ok(map[string]any{})
				go m.turn(s, req.Text)
			}
		case "agent.cancel":
			if s := m.get(req.Session); s != nil {
				select {
				case s.cancel <- struct{}{}:
				default:
				}
			}
			ok(map[string]any{})
		case "agent.approve":
			s := m.get(req.Session)
			if s == nil {
				fail("NO_SESSION", "no such session")
				continue
			}
			m.mu.Lock()
			ch := s.pend[req.Approval]
			m.Answers = append(m.Answers, req)
			m.mu.Unlock()
			if ch == nil || (req.Decision != "approve" && req.Decision != "deny" && req.Decision != "always") {
				fail("EINVAL", "no pending approval")
				continue
			}
			ch <- req.Decision
			ok(map[string]any{})
		case "agent.transcript":
			s := m.get(req.Session)
			if s == nil {
				fail("NO_SESSION", "no such session")
				continue
			}
			m.mu.Lock()
			var out []json.RawMessage
			for i, r := range s.records {
				if int64(i+1) > req.Since {
					out = append(out, r)
				}
			}
			m.mu.Unlock()
			ok(map[string]any{"records": out})
		default:
			fail("UNKNOWN_OP", "unknown op "+req.Op)
		}
	}
}

func (m *Mock) get(id string) *mockSess {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sess[id]
}

func (m *Mock) emit(s *mockSess, kind string, d map[string]any) {
	m.mu.Lock()
	s.seq++
	d["seq"] = s.seq
	rec := map[string]any{"ts": time.Now().UnixMilli(), "kind": kind}
	for k, v := range d {
		rec[k] = v
	}
	rb, _ := json.Marshal(rec)
	s.records = append(s.records, rb)
	b, _ := json.Marshal(map[string]any{"event": "agent." + kind, "sid": s.id, "ts": time.Now().UnixMilli(), "data": d})
	for _, ch := range s.subs {
		select {
		case ch <- b:
		default:
		}
	}
	m.mu.Unlock()
}

func (m *Mock) turn(s *mockSess, text string) {
	defer func() { m.mu.Lock(); s.busy = false; m.mu.Unlock() }()
	m.emit(s, "user", map[string]any{"text": text})
	for i := 1; i <= m.Approvals; i++ {
		id := fmt.Sprintf("ap%d", i)
		call := fmt.Sprintf("c%d", i)
		m.emit(s, "tool_call", map[string]any{"id": call, "name": "write_file", "args": map[string]any{"path": "out.txt"}})
		ch := make(chan string, 1)
		m.mu.Lock()
		s.pend[id] = ch
		m.mu.Unlock()
		m.emit(s, "approval", map[string]any{"id": id, "call": call, "class": "write", "tool": "write_file", "summary": "write out.txt"})
		var d string
		select {
		case d = <-ch:
		case <-s.cancel:
			d = "deny"
		}
		m.emit(s, "decision", map[string]any{"id": id, "call": call, "class": "write", "decision": d, "by": "user"})
		m.emit(s, "tool_result", map[string]any{"id": call, "name": "write_file", "ok": d != "deny", "summary": d})
	}
	if m.Fail {
		m.emit(s, "turn_end", map[string]any{"reason": "error", "text": "provider failed"})
		return
	}
	if m.Reasoning != "" {
		m.emit(s, "thinking", map[string]any{})
		m.emit(s, "reasoning", map[string]any{"ms": 4000, "text": m.Reasoning})
	}
	m.emit(s, "assistant", map[string]any{"text": "done"})
	m.emit(s, "turn_end", map[string]any{"reason": "final", "text": "done"})
}
