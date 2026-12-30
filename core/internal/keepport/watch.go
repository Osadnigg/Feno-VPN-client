// FenOsa · 2026-12-30 · GPL-3.0

package keepport

import (
	"net"
	"sync"
	"time"
)

// A program that is closed and opened again wants its port back, and macOS refuses it as long as the core has the same one on some address.
// Without a look at the sockets of the system that would last until the connection counts as idle, which takes minutes.
const checks = time.Second

var kept = &watch{taken: takenPorts}

type watch struct {
	taken func() (map[uint16]bool, error) // the UDP ports that other programs have

	mu    sync.Mutex
	conns map[*net.UDPConn]uint16
}

func (w *watch) add(conn *net.UDPConn, port uint16) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.conns) == 0 {
		w.conns = make(map[*net.UDPConn]uint16)
		go w.run()
	}
	w.conns[conn] = port
}

func (w *watch) run() {
	ticker := time.NewTicker(checks)
	defer ticker.Stop()
	for range ticker.C {
		if !w.check() {
			return
		}
	}
}

// check closes the sockets whose program is gone, and says whether others are left.
func (w *watch) check() (goOn bool) {
	w.mu.Lock()
	known := make(map[*net.UDPConn]uint16, len(w.conns))
	for conn, port := range w.conns {
		known[conn] = port
	}
	w.mu.Unlock()

	// Those that came meanwhile are not in known, so an old look at the system cannot be wrong about them.
	taken, err := w.taken()
	for conn, port := range known {
		closed := isClosed(conn)
		if !closed && err == nil && !taken[port] {
			_ = conn.Close()
			closed = true
		}
		if !closed {
			delete(known, conn)
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	for conn := range known {
		delete(w.conns, conn)
	}
	return len(w.conns) > 0
}

func isClosed(conn *net.UDPConn) bool {
	raw, err := conn.SyscallConn()
	return err != nil || raw.Control(func(uintptr) {}) != nil
}
