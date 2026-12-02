// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

// Package junocode is a small client for the junocode daemon socket
// (protocol v1: u32 length in host byte order, then a JSON object).
package junocode

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxRequest = 64 << 10
	maxReply   = 1 << 20
)

// SocketPath is the default daemon socket of the current user.
func SocketPath() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "junocode", "sock")
	}
	return "/tmp/junocode-" + strconv.Itoa(os.Getuid()) + "/sock"
}

// Error is an error reply.
type Error struct {
	Code string `json:"code"`
	Msg  string `json:"msg"`
}

func (e *Error) Error() string { return "junocode: " + e.Code + ": " + e.Msg }

// Request is one client frame.
type Request struct {
	ID       int64             `json:"id"`
	Op       string            `json:"op"`
	Session  string            `json:"session,omitempty"`
	Kind     string            `json:"kind,omitempty"`
	Cwd      string            `json:"cwd,omitempty"`
	Policy   string            `json:"policy,omitempty"`
	Text     string            `json:"text,omitempty"`
	Purge    bool              `json:"purge,omitempty"`
	Approve  map[string]string `json:"approve,omitempty"`
	Approval string            `json:"approval,omitempty"`
	Decision string            `json:"decision,omitempty"`
	Since    int64             `json:"since,omitempty"`
}

// Info is the part of a session record the client uses.
type Info struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// Reply is one daemon frame: a reply or an event.
type Reply struct {
	ID      int64             `json:"id,omitempty"`
	OK      bool              `json:"ok,omitempty"`
	Err     *Error            `json:"err,omitempty"`
	Stream  string            `json:"stream,omitempty"`
	Event   string            `json:"event,omitempty"`
	Session *Info             `json:"session,omitempty"`
	SID     string            `json:"sid,omitempty"`
	Dropped int               `json:"dropped,omitempty"`
	Data    json.RawMessage   `json:"data,omitempty"`
	Records []json.RawMessage `json:"records,omitempty"`
}

// Client is one connection after the hello.
type Client struct {
	c    net.Conn
	next atomic.Int64
	wmu  sync.Mutex
}

// Dial connects to the socket at path and performs the hello.
func Dial(path string) (*Client, error) {
	nc, err := net.DialTimeout("unix", path, 3*time.Second)
	if err != nil {
		return nil, err
	}
	c := &Client{c: nc}
	if err := c.write(map[string]any{"v": 1, "caps": []string{}}); err != nil {
		nc.Close()
		return nil, err
	}
	var r Reply
	if err := c.Read(&r); err != nil {
		nc.Close()
		return nil, err
	}
	if r.Err != nil {
		nc.Close()
		return nil, r.Err
	}
	return c, nil
}

// Close closes the connection; a blocked Read returns an error.
func (c *Client) Close() error { return c.c.Close() }

func (c *Client) write(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(body) > maxRequest {
		return errors.New("junocode: request too large")
	}
	buf := make([]byte, 4+len(body))
	binary.NativeEndian.PutUint32(buf, uint32(len(body)))
	copy(buf[4:], body)
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.c.Write(buf)
	return err
}

// Read decodes the next frame.
func (c *Client) Read(r *Reply) error {
	var hdr [4]byte
	if _, err := io.ReadFull(c.c, hdr[:]); err != nil {
		return err
	}
	n := binary.NativeEndian.Uint32(hdr[:])
	if n < 2 || n > maxReply {
		return fmt.Errorf("junocode: bad frame length %d", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(c.c, body); err != nil {
		return err
	}
	*r = Reply{}
	return json.Unmarshal(body, r)
}

// Send writes a request with a fresh id.
func (c *Client) Send(req Request) (int64, error) {
	req.ID = c.next.Add(1)
	return req.ID, c.write(req)
}

// Call sends req and reads the frame that answers it. Do not use it on a
// connection that carries a stream.
func (c *Client) Call(req Request) (Reply, error) {
	var r Reply
	id, err := c.Send(req)
	if err != nil {
		return r, err
	}
	for {
		if err := c.Read(&r); err != nil {
			return r, err
		}
		if r.ID != id && r.ID != 0 {
			continue
		}
		if r.Err != nil {
			return r, r.Err
		}
		return r, nil
	}
}
