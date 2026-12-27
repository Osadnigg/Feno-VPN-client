// FenOsa · 2026-12-23 · GPL-3.0

package rpc

import (
	"net/netip"
	"slices"
	"time"

	"FenOsaCore/internal/netmon"

	"github.com/sagernet/sing/common/control"
)

// egress is how traffic has to leave the computer without going through our own Tun.
func (c *core) egress() (interfaceName string, mark uint32) {
	return nameOf(netmon.DefaultInterface()), c.redirectMark.Load()
}

func nameOf(network *control.Interface) string {
	if network == nil {
		return ""
	}
	return network.Name
}

// followNetwork moves the running Xray instances to the new interface when the network changes. It has to come before
// the first question, because the answers read the monitor.
func (c *core) followNetwork() {
	netmon.Start()
	monitor := netmon.Monitor()
	if monitor == nil {
		return
	}
	last := monitor.DefaultInterface()
	monitor.RegisterCallback(func(network *control.Interface, _ int) {
		// The interface comes from the call: the monitor itself may still name the one before.
		stack := c.xray.Load()
		for _, instance := range stack.Instances() {
			instance.SetEgress(nameOf(network), c.redirectMark.Load())
		}
		if network != nil && !isSameNetwork(last, network) {
			// The connections that Xray keeps for the next requests (XHTTP, gRPC, Mux) lead through the network before. Without this
			// nothing would load until each of them has given up. Not in the callback, which holds up the monitor.
			go stack.Recycle(recyclePause)
		}
		last = network
	})
}

// recyclePause is how long a network may take to settle: it often comes in several steps.
const recyclePause = 2 * time.Second

// isSameNetwork tells whether connections go on. IPv6 addresses for privacy come and go all the time, so those of IPv4 count if there are any.
func isSameNetwork(before, now *control.Interface) bool {
	if before == nil || now == nil {
		return before == now
	}
	return before.Index == now.Index && before.Name == now.Name && slices.Equal(addressesOf(before), addressesOf(now))
}

func addressesOf(network *control.Interface) []netip.Prefix {
	isIPv4 := func(address netip.Prefix) bool { return address.Addr().Is4() }
	if !slices.ContainsFunc(network.Addresses, isIPv4) {
		return network.Addresses
	}
	addresses := slices.DeleteFunc(slices.Clone(network.Addresses), func(address netip.Prefix) bool { return !isIPv4(address) })
	slices.SortFunc(addresses, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return addresses
}
