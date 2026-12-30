// FenOsa · 2026-12-30 · GPL-3.0

package keepport

import (
	"math/bits"
	"os"

	"github.com/sagernet/sing/common/control"
	"github.com/sagernet/sing/common/winiphlpapi"
)

const isPossible = true

// besideOthers: Windows lets one program have a port on all addresses and another one on a single address, without any option.
func besideOthers() control.Func { return nil }

func takenPorts() (map[uint16]bool, error) {
	if err := winiphlpapi.LoadExtendedTable(); err != nil {
		return nil, err
	}
	ports := make(map[uint16]bool)
	own := uint32(os.Getpid())
	add := func(port, pid uint32) {
		if pid != own {
			ports[bits.ReverseBytes16(uint16(port))] = true // in the order of the network
		}
	}
	v4, err := winiphlpapi.GetExtendedUdpTable()
	if err != nil {
		return nil, err
	}
	for _, row := range v4 {
		add(row.DwLocalPort, row.DwOwningPid)
	}
	v6, err := winiphlpapi.GetExtendedUdp6Table()
	if err != nil {
		return nil, err
	}
	for _, row := range v6 {
		add(row.DwLocalPort, row.DwOwningPid)
	}
	return ports, nil
}
