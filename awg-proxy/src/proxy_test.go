package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/conn/bindtest"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	"github.com/djylb/netx"
	"github.com/djylb/netx/socks5"
	"golang.org/x/net/dns/dnsmessage"
)

func TestBindProxyUDPConflictReleasesTCP(t *testing.T) {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	addr := udp.LocalAddr().(*net.UDPAddr).AddrPort()
	if _, _, err := bindProxy(addr); err == nil || !strings.Contains(err.Error(), "bind proxy UDP") {
		t.Fatalf("expected UDP port conflict, got %v", err)
	}
	tcp, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		t.Fatalf("TCP port was left occupied: %v", err)
	}
	tcp.Close()
}

func TestProxyThroughAmneziaWG(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	clientIPs := []netip.Addr{netip.MustParseAddr("10.77.0.2"), netip.MustParseAddr("fd00::2")}
	peerIPs := []netip.Addr{netip.MustParseAddr("10.77.0.1"), netip.MustParseAddr("fd00::1")}
	binds := bindtest.NewChannelBinds()
	var output bytes.Buffer
	logger := log.New(&output, "", 0)
	clientStatus := &tunnelStatus{logger: logger, peers: make(map[*device.Peer]tunnelPeerStatus)}
	peerStatus := &tunnelStatus{logger: logger, peers: make(map[*device.Peer]tunnelPeerStatus)}
	client, clientStack, clientKey := testTunnel(t, clientIPs, peerIPs[:1], binds[0], &device.Logger{Verbosef: clientStatus.logf, Errorf: device.DiscardLogf})
	peer, peerStack, peerKey := testTunnel(t, peerIPs, nil, binds[1], &device.Logger{Verbosef: peerStatus.logf, Errorf: device.DiscardLogf})
	setPeer(t, client, peerKey, 1, peerIPs)
	setPeer(t, peer, clientKey, 2, clientIPs)
	clientStatus.poll(client)
	peerStatus.poll(peer)
	if output.Len() != 0 {
		t.Fatalf("logged before traffic: %q", output.String())
	}
	queries := serveTestDNS(t, peerStack, peerIPs[0])

	tcpTarget, err := peerStack.ListenTCPAddrPort(netip.AddrPortFrom(peerIPs[0], 8080))
	if err != nil {
		t.Fatal(err)
	}
	defer tcpTarget.Close()
	go func() {
		client, err := tcpTarget.Accept()
		if err == nil {
			defer client.Close()
			io.WriteString(client, "from tunnel")
		}
	}()

	p := profile{bind: netip.MustParseAddrPort("127.0.0.1:0"), addresses: clientIPs, dns: peerIPs[:1], username: "test", password: "pass"}
	tcp, udp, err := bindProxy(p.bind)
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	server := setupProxy(ctx, p, udp, clientStack)
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Serve(tcp)
	}()
	defer func() {
		server.Close()
		<-done
	}()

	clientProxy := &socks5.Dialer{ProxyAddr: tcp.Addr().String(), Username: p.username, Password: p.password}
	tunneledTCP, err := clientProxy.DialContext(ctx, "tcp", "awg.test:8080")
	if err != nil {
		t.Fatal(err)
	}
	defer tunneledTCP.Close()
	tunneledTCP.SetDeadline(time.Now().Add(5 * time.Second))
	if reply, err := io.ReadAll(tunneledTCP); err != nil || string(reply) != "from tunnel" {
		t.Fatalf("TCP reply %q, error %v", reply, err)
	}
	clientStatus.poll(client)
	peerStatus.poll(peer)
	clientStatus.poll(client)
	peerStatus.poll(peer)
	if got, want := output.String(), "AWG: handshake successful\nAWG: handshake successful\n"; got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}

	association, err := clientProxy.ListenPacket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer association.Close()
	if got, want := association.RelayAddr(), tcp.Addr().(*net.TCPAddr).AddrPort(); got != want {
		t.Fatalf("UDP relay %s, expected the TCP proxy address %s", got, want)
	}
	for _, ip := range peerIPs {
		dst := netip.AddrPortFrom(ip, 5353)
		udpTarget, err := peerStack.ListenUDPAddrPort(dst)
		if err != nil {
			t.Fatal(err)
		}
		defer udpTarget.Close()
		go func() {
			buf := make([]byte, 128)
			n, src, err := udpTarget.ReadFrom(buf)
			if err == nil {
				udpTarget.WriteTo(buf[:n], src)
			}
		}()
		association.SetDeadline(time.Now().Add(5 * time.Second))
		target := netx.AddrFromAddrPort(dst)
		if ip.Is4() {
			target = netx.HostAddr("awg.test", dst.Port())
		}
		if _, err := association.WriteTo([]byte("UDP through tunnel"), target); err != nil {
			t.Fatal(err)
		}
		var buf [128]byte
		n, from, err := association.ReadFrom(buf[:])
		if err != nil || from.IP != ip || string(buf[:n]) != "UDP through tunnel" {
			t.Fatalf("UDP reply from %s for %s: %q, error %v", from, ip, buf[:n], err)
		}
	}

	if n := queries.Load(); n != 1 {
		t.Fatalf("TCP and UDP resolved the same name %d times, want one A query", n)
	}

	wrong := &socks5.Dialer{ProxyAddr: tcp.Addr().String(), Username: p.username, Password: "wrong"}
	if connection, err := wrong.DialContext(ctx, "tcp", tcpTarget.Addr().String()); err == nil {
		connection.Close()
		t.Fatal("TCP accepted wrong password")
	}
	if association, err := wrong.ListenPacket(ctx); err == nil {
		association.Close()
		t.Fatal("UDP accepted wrong password")
	}
}

func serveTestDNS(t *testing.T, stack *netstack.Net, ip netip.Addr) *atomic.Int32 {
	var queries atomic.Int32
	t.Helper()
	socket, err := stack.ListenUDPAddrPort(netip.AddrPortFrom(ip, 53))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { socket.Close() })
	go func() {
		var buf [512]byte
		for {
			n, source, err := socket.ReadFrom(buf[:])
			if err != nil {
				return
			}
			var request dnsmessage.Message
			if request.Unpack(buf[:n]) != nil || len(request.Questions) != 1 {
				continue
			}
			question := request.Questions[0]
			reply := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: request.ID, Response: true, RecursionAvailable: true},
				Questions: request.Questions,
			}
			if question.Type == dnsmessage.TypeA && question.Name.String() == "awg.test." {
				queries.Add(1)
				reply.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: question.Name, Class: question.Class, TTL: 60},
					Body:   &dnsmessage.AResource{A: ip.As4()},
				}}
			}
			if data, err := reply.Pack(); err == nil {
				socket.WriteTo(data, source)
			}
		}
	}()
	return &queries
}

func testTunnel(t *testing.T, addresses, dns []netip.Addr, bind conn.Bind, logger *device.Logger) (*device.Device, *netstack.Net, *ecdh.PublicKey) {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tun, stack, err := netstack.CreateNetTUN(addresses, dns, device.DefaultMTU)
	if err != nil {
		t.Fatal(err)
	}
	dev := device.NewDevice(tun, bind, logger)
	t.Cleanup(dev.Close)
	config := fmt.Sprintf("private_key=%x\nheader_protection_key=%s\ns1=16\ns2=16\ns3=16\ns4=16\nrandom_trailers=true\ndisable_cookies=true\n", key.Bytes(), strings.Repeat("12", 32))
	if err := dev.IpcSet(config); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	return dev, stack, key.PublicKey()
}

func setPeer(t *testing.T, dev *device.Device, key *ecdh.PublicKey, port int, addresses []netip.Addr) {
	t.Helper()
	config := fmt.Sprintf("public_key=%x\nendpoint=127.0.0.1:%d\n", key.Bytes(), port)
	for _, ip := range addresses {
		config += fmt.Sprintf("allowed_ip=%s\n", netip.PrefixFrom(ip, ip.BitLen()))
	}
	if err := dev.IpcSet(config); err != nil {
		t.Fatal(err)
	}
}
