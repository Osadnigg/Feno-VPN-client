// FenOsa · 2026-12-30 · GPL-3.0

// splitcheck measures a program that is not chosen for the VPN: the port that it leaves with and its speed. Only for checks.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"FenOsaCore/internal/boxmain"
	"FenOsaCore/internal/sysdns"

	"github.com/sagernet/quic-go"
	"github.com/sagernet/quic-go/http3"
	"github.com/sagernet/sing-box/option"
)

const mb = 1000 * 1000

func must(err error) {
	if err != nil {
		fmt.Println("!!!", err)
		os.Exit(1)
	}
}

func main() {
	switch os.Args[1] {
	case "serve":
		serve(os.Args[2])
	case "socks":
		socks()
	case "measure":
		measure()
	case "port":
		port, _ := strconv.Atoi(os.Args[2])
		fmt.Println(string(mustJSON(ports(port))))
	case "again":
		again()
	case "get":
		get(os.Args[2])
	}
}

func mustJSON(value any) []byte {
	text, err := json.Marshal(value)
	must(err)
	return text
}

func serve(config string) {
	content, err := os.ReadFile(config)
	must(err)
	if runtime.GOOS == "darwin" {
		must(sysdns.Prepare())
	}
	box, cancel, err := boxmain.Create(content, func(context.Context) {}, func(options *option.Options) {
		if runtime.GOOS == "darwin" {
			sysdns.AdjustInbound(options)
		}
	})
	must(err)
	if runtime.GOOS == "darwin" {
		must(sysdns.Apply(box.Network().InterfaceMonitor()))
	}
	fmt.Println("UP")
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	go func() { // Windows has no signal for this
		for {
			if _, err := os.Stat(config + ".stop"); err == nil {
				stop <- os.Interrupt
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	<-stop
	sysdns.Release()
	cancel()
	_ = box.Close()
}

// socks stands for the VPN server and names who has come through it.
func socks() {
	listener, err := net.Listen("tcp", "127.0.0.1:2090")
	must(err)
	fmt.Println("SOCKS")
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			in := bufio.NewReader(conn)
			head := make([]byte, 2)
			if _, err := io.ReadFull(in, head); err != nil {
				return
			}
			io.CopyN(io.Discard, in, int64(head[1]))
			conn.Write([]byte{5, 0})
			ask := make([]byte, 4)
			if _, err := io.ReadFull(in, ask); err != nil {
				return
			}
			host := ""
			switch ask[3] {
			case 1:
				ip := make([]byte, 4)
				io.ReadFull(in, ip)
				host = net.IP(ip).String()
			case 3:
				size, _ := in.ReadByte()
				name := make([]byte, size)
				io.ReadFull(in, name)
				host = string(name)
			case 4:
				ip := make([]byte, 16)
				io.ReadFull(in, ip)
				host = net.IP(ip).String()
			}
			number := make([]byte, 2)
			io.ReadFull(in, number)
			target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(number))))
			fmt.Println("THROUGH THE SERVER", ask[1], target)
			if ask[1] != 1 {
				conn.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
				return
			}
			out, err := net.DialTimeout("tcp", target, 10*time.Second)
			if err != nil {
				conn.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
				return
			}
			defer out.Close()
			conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
			go io.Copy(out, in)
			io.Copy(conn, out)
		}()
	}
}

// stun asks a server which address and port it sees.
func stun(conn *net.UDPConn, server string) (string, error) {
	to, err := net.ResolveUDPAddr("udp4", server)
	if err != nil {
		return "", err
	}
	ask := make([]byte, 20)
	binary.BigEndian.PutUint16(ask, 1)
	binary.BigEndian.PutUint32(ask[4:], 0x2112A442)
	rand.Read(ask[8:])
	answer := make([]byte, 1500)
	for range 4 {
		conn.WriteToUDP(ask, to)
		conn.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := conn.ReadFromUDP(answer)
		if err != nil || n < 20 {
			continue
		}
		for at := 20; at+8 <= n; {
			kind, size := binary.BigEndian.Uint16(answer[at:]), int(binary.BigEndian.Uint16(answer[at+2:]))
			if kind == 0x20 {
				return strconv.Itoa(int(binary.BigEndian.Uint16(answer[at+6:]) ^ 0x2112)), nil // the address stays out of the log
			}
			at += 4 + (size+3)&^3
		}
	}
	return "", errors.New("no answer")
}

type seen struct {
	Local int    `json:"local"`
	A     string `json:"seen_by_a"`
	B     string `json:"seen_by_b"`
}

func ports(port int) seen {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		return seen{A: err.Error()}
	}
	defer conn.Close()
	s := seen{Local: conn.LocalAddr().(*net.UDPAddr).Port}
	for _, one := range []struct {
		server string
		to     *string
	}{{"stun.cloudflare.com:3478", &s.A}, {"stun.l.google.com:19302", &s.B}} {
		if *one.to, err = stun(conn, one.server); err != nil {
			*one.to = err.Error()
		}
	}
	return s
}

// again is a program that is opened, closed and opened again with the same port.
func again() {
	const port = 45103
	fmt.Println("first", string(mustJSON(ports(port))))
	began := time.Now()
	for {
		conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: port})
		if err == nil {
			conn.Close()
			fmt.Printf("the port is free again after %.1f s\n", time.Since(began).Seconds())
			break
		}
		if time.Since(began) > 20*time.Second {
			fmt.Println("!!! the port is still taken after 20 s:", err)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Println("second", string(mustJSON(ports(port))))
}

func get(address string) {
	client := http.Client{Timeout: 15 * time.Second}
	res, err := client.Get(address)
	if err != nil {
		fmt.Println("ERROR", err)
		return
	}
	defer res.Body.Close()
	n, err := io.Copy(io.Discard, res.Body)
	fmt.Println("GOT", res.StatusCode, n, err)
}

// speed loads for some seconds with several connections, and leaves out the first one of them, when they are only getting faster.
func speed(transport func() http.RoundTripper, connections int) float64 {
	const seconds = 6
	ctx, cancel := context.WithTimeout(context.Background(), (seconds+1)*time.Second)
	defer cancel()
	var total atomic.Int64
	var wait sync.WaitGroup
	for range connections {
		wait.Go(func() {
			client := http.Client{Transport: transport()}
			buffer := make([]byte, 256<<10)
			for ctx.Err() == nil {
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://speed.cloudflare.com/__down?bytes=%d", 50*mb), nil)
				res, err := client.Do(req)
				if err != nil {
					time.Sleep(100 * time.Millisecond)
					continue
				}
				if res.StatusCode != 200 {
					fmt.Println("status", res.StatusCode)
					time.Sleep(time.Second)
				}
				for {
					n, err := res.Body.Read(buffer)
					total.Add(int64(n))
					if err != nil {
						break
					}
				}
				res.Body.Close()
			}
		})
	}
	time.Sleep(time.Second)
	before, began := total.Load(), time.Now()
	<-ctx.Done()
	mbit := float64(total.Load()-before) * 8 / mb / time.Since(began).Seconds()
	wait.Wait()
	return float64(int(mbit))
}

func latency() float64 {
	var sum time.Duration
	const count = 20
	for range count {
		began := time.Now()
		conn, err := net.DialTimeout("tcp", netip.MustParseAddrPort("1.1.1.1:443").String(), 5*time.Second)
		if err != nil {
			return -1
		}
		sum += time.Since(began)
		conn.Close()
	}
	return float64(sum.Microseconds()/count) / 1000
}

func measure() {
	tcp := func() http.RoundTripper { return &http.Transport{TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{}} }
	udp := func() http.RoundTripper {
		return &http3.Transport{TLSClientConfig: &tls.Config{}, QUICConfig: &quic.Config{MaxIdleTimeout: 10 * time.Second, InitialStreamReceiveWindow: 4 << 20, MaxStreamReceiveWindow: 32 << 20, MaxConnectionReceiveWindow: 64 << 20}}
	}
	result := map[string]any{"ports": ports(45101), "ms": latency()}
	result["tcp1"] = speed(tcp, 1)
	result["tcp4"] = speed(tcp, 4)
	result["udp4"] = speed(udp, 4)
	fmt.Println(string(mustJSON(result)))
}
