// FenOsa · 2026-12-30 · GPL-3.0

package keepport

import (
	"errors"
	"net"
	"testing"
)

func listen(t *testing.T) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestPortsOfClosedProgramsAreGivenBack(t *testing.T) {
	stays, goes, done := listen(t), listen(t), listen(t)
	taken, problem := map[uint16]bool{1: true}, error(nil)
	w := &watch{
		taken: func() (map[uint16]bool, error) { return taken, problem },
		conns: map[*net.UDPConn]uint16{stays: 1, goes: 2, done: 1},
	}
	_ = done.Close()

	problem = errors.New("nobody knows")
	if !w.check() || isClosed(goes) || len(w.conns) != 2 {
		t.Fatal("without the list of the system only what is closed already may be forgotten")
	}
	problem = nil
	if !w.check() || !isClosed(goes) || isClosed(stays) || len(w.conns) != 1 {
		t.Fatal("the port of a program that is gone was not given back, or another one was")
	}
	taken = nil
	if w.check() || !isClosed(stays) {
		t.Fatal("with nothing left the watch has to end")
	}
}

func TestSystemNamesPortsOfOthers(t *testing.T) {
	if !isPossible {
		t.Skip("not on this system")
	}
	own := listen(t).LocalAddr().(*net.UDPAddr).Port
	ports, err := takenPorts()
	if err != nil {
		t.Fatal(err)
	}
	if ports[uint16(own)] || len(ports) == 0 {
		t.Fatalf("%d ports of others, the own one among them: %v", len(ports), ports[uint16(own)])
	}
}
