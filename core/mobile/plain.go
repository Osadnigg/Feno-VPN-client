// FenOsa · 2026-12-26 · GPL-3.0

package mobile

import (
	"context"
	"net"
	"runtime"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-tun"
	N "github.com/sagernet/sing/common/network"
)

// needsPlain is true where the stack of the tunnel must not join a connection with its socket by itself. It uses the system calls sendmsg,
// sendmmsg and recvmmsg for that. x86 with 32 bits has them only since Linux 4.3: on tablets with Android 5 to 7 all but the first piece of
// data ended the connection with "function not implemented". Android 8 to 10 even ends the app that uses them there, because its own library
// takes another way. The usual copying goes through calls that every Android has.
const needsPlain = runtime.GOARCH == "386"

// plainTracker makes every connection a plain one.
type plainTracker struct{}

func (plainTracker) RoutedConnection(_ context.Context, conn net.Conn, _ adapter.InboundContext, _ adapter.Rule, _ adapter.Outbound) net.Conn {
	return plainConn{conn}
}

func (plainTracker) RoutedPacketConnection(_ context.Context, conn N.PacketConn, _ adapter.InboundContext, _ adapter.Rule, _ adapter.Outbound) N.PacketConn {
	return plainPacketConn{conn}
}

func (plainTracker) RoutedFlow(context.Context, adapter.InboundContext, adapter.Rule, adapter.Outbound) tun.FlowTracker {
	return nil
}

// plainConn still shows what is below it, which has to hear whether the server has answered, but nobody may read or write past it.
type plainConn struct{ net.Conn }

func (c plainConn) Upstream() any           { return c.Conn }
func (c plainConn) ReaderReplaceable() bool { return false }
func (c plainConn) WriterReplaceable() bool { return false }

// plainPacketConn is the same for UDP.
type plainPacketConn struct{ N.PacketConn }

func (c plainPacketConn) Upstream() any           { return c.PacketConn }
func (c plainPacketConn) ReaderReplaceable() bool { return false }
func (c plainPacketConn) WriterReplaceable() bool { return false }
