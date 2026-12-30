// FenOsa · 2026-12-30 · GPL-3.0

package keepport

import (
	"encoding/binary"
	"errors"
	"os"

	"github.com/sagernet/sing/common/control"

	"golang.org/x/sys/unix"
)

const isPossible = true

// besideOthers: without SO_REUSEADDR macOS refuses a port that another program has on all addresses.
func besideOthers() control.Func { return control.ReuseAddrOnly() }

// The list has a head, and then for each socket several parts that begin with their length and kind. See bsd/netinet/in_pcblist.c.
const (
	kindSocket = 0x001 // XSO_SOCKET
	kindPcb    = 0x010 // XSO_INPCB
	portPlace  = 18    // inp_lport in xinpcb_n
	pidPlace   = 68    // so_last_pid in xsocket_n
)

func takenPorts() (map[uint16]bool, error) {
	list, err := unix.SysctlRaw("net.inet.udp.pcblist_n")
	if err != nil {
		return nil, err
	}
	return portsIn(list, uint32(os.Getpid()))
}

func portsIn(list []byte, own uint32) (map[uint16]bool, error) {
	if len(list) < 4 {
		return nil, errors.New("the list of the sockets is empty")
	}
	ports := make(map[uint16]bool)
	port := uint16(0)
	for at := int(binary.NativeEndian.Uint32(list)); at+8 <= len(list); {
		size, kind := int(binary.NativeEndian.Uint32(list[at:])), binary.NativeEndian.Uint32(list[at+4:])
		if size < 8 || at+size > len(list) {
			break // the head stands once more at the end, and is shorter than it says after the last socket
		}
		part := list[at : at+size]
		switch {
		case kind == kindPcb && size >= portPlace+2:
			port = binary.BigEndian.Uint16(part[portPlace:])
		case kind == kindSocket && size >= pidPlace+4:
			if binary.NativeEndian.Uint32(part[pidPlace:]) != own {
				ports[port] = true
			}
		}
		at += (size + 7) &^ 7
	}
	if len(ports) == 0 { // there are always some, so the list has another form than here
		return nil, errors.New("the list of the sockets cannot be read")
	}
	return ports, nil
}
