package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	"github.com/djylb/netx"
	"github.com/djylb/netx/socks5"
)

func serveProfile(ctx context.Context, p profile, logger *log.Logger) error {
	tcp, udp, err := bindProxy(p.bind)
	if err != nil {
		return err
	}
	defer tcp.Close()
	defer udp.Close()

	dev, stack, err := openTunnel(ctx, p, logger)
	if err != nil {
		return err
	}
	defer dev.Close()
	server := setupProxy(ctx, p, udp, stack)
	defer server.Close()
	stop := context.AfterFunc(ctx, func() { server.Close() })
	defer stop()

	logger.Printf("SOCKS5 listening on %s for TCP and UDP", tcp.Addr())
	if err := server.Serve(tcp); err != nil && ctx.Err() == nil {
		return fmt.Errorf("serve SOCKS5: %w", err)
	}
	return nil
}

func bindProxy(bind netip.AddrPort) (*net.TCPListener, *net.UDPConn, error) {
	family := "4"
	if bind.Addr().Is6() {
		family = "6"
	}
	tcp, err := net.ListenTCP("tcp"+family, net.TCPAddrFromAddrPort(bind))
	if err != nil {
		return nil, nil, fmt.Errorf("bind proxy TCP: %w", err)
	}
	address := tcp.Addr().(*net.TCPAddr).AddrPort()
	udp, err := net.ListenUDP("udp"+family, net.UDPAddrFromAddrPort(address))
	if err != nil {
		tcp.Close()
		return nil, nil, fmt.Errorf("bind proxy UDP: %w", err)
	}
	return tcp, udp, nil
}

func setupProxy(ctx context.Context, p profile, udp *net.UDPConn, stack *netstack.Net) *socks5.Server {
	relay := p.relay
	if !relay.IsValid() {
		relay = netip.IPv4Unspecified()
		if p.bind.Addr().Is6() {
			relay = netip.IPv6Unspecified()
		}
	}
	var localAddresses [2]netip.Addr
	for _, address := range p.addresses {
		family := addressFamily(address)
		if !localAddresses[family].IsValid() {
			localAddresses[family] = address
		}
	}

	resolver := newResolver(p, stack.DialContext)
	server := &socks5.Server{
		UDPSocket: udp,
		UDPAddr: func(_ *socks5.Request, local net.Addr) netx.Addr {
			return netx.Addr{IP: relay, Port: uint16(local.(*net.UDPAddr).Port)}
		},
		Dial: func(ctx context.Context, req *socks5.Request) (net.Conn, error) {
			return resolver.dialTCP(ctx, req.Dst)
		},
		DialPacket: func(_ context.Context, _ *socks5.Request) (socks5.PacketConn, error) {
			return openTunnelPackets(ctx, stack, resolver, localAddresses)
		},
	}
	if p.username != "" {
		server.Auth = []socks5.Authenticator{socks5.Credentials(map[string]string{p.username: p.password})}
	}
	return server
}

type tunnelPackets struct {
	ctx      context.Context
	cancel   context.CancelFunc
	sockets  [2]net.PacketConn
	resolver *tunnelResolver
	replies  chan tunnelReply
}

type tunnelReply struct {
	data   []byte
	source netx.Addr
	err    error
	copied chan<- struct{}
}

func openTunnelPackets(ctx context.Context, stack *netstack.Net, resolver *tunnelResolver, addresses [2]netip.Addr) (*tunnelPackets, error) {
	ctx, cancel := context.WithCancel(ctx)
	p := &tunnelPackets{ctx: ctx, cancel: cancel, resolver: resolver, replies: make(chan tunnelReply)}
	for i, address := range addresses {
		if !address.IsValid() {
			continue
		}
		socket, err := stack.ListenUDPAddrPort(netip.AddrPortFrom(address, 0))
		if err != nil {
			p.Close()
			return nil, err
		}
		p.sockets[i] = socket
		go p.forwardReplies(socket)
	}
	return p, nil
}

func (p *tunnelPackets) forwardReplies(socket net.PacketConn) {
	// Each socket reuses its buffer once ReadFrom has copied the datagram.
	buffer := make([]byte, 65535)
	copied := make(chan struct{}, 1)
	for {
		n, source, err := socket.ReadFrom(buffer)
		reply := tunnelReply{buffer[:n], netx.AddrFromNetAddr(source), err, copied}
		select {
		case p.replies <- reply:
		case <-p.ctx.Done():
			return
		}
		if err != nil {
			return
		}
		select {
		case <-copied:
		case <-p.ctx.Done():
			return
		}
	}
}

func addressFamily(ip netip.Addr) int {
	if ip.Is6() && !ip.Is4In6() {
		return 1
	}
	return 0
}

func (p *tunnelPackets) WriteTo(data []byte, dst netx.Addr) (int, error) {
	if dst.IP.IsValid() {
		return p.writeToIP(data, netip.AddrPortFrom(dst.IP, dst.Port))
	}
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	addresses, err := p.resolver.lookup(ctx, dst.Host())
	if err != nil {
		return 0, err
	}
	lastErr := errors.New("no usable tunnel address for UDP destination")
	for _, ip := range addresses {
		written, err := p.writeToIP(data, netip.AddrPortFrom(ip, dst.Port))
		if err == nil {
			return written, nil
		}
		lastErr = err
	}
	return 0, lastErr
}

func (p *tunnelPackets) writeToIP(data []byte, dst netip.AddrPort) (int, error) {
	socket := p.sockets[addressFamily(dst.Addr())]
	if socket == nil {
		return 0, fmt.Errorf("tunnel has no address for this UDP destination family")
	}
	return socket.WriteTo(data, net.UDPAddrFromAddrPort(dst))
}

func (p *tunnelPackets) ReadFrom(data []byte) (int, netx.Addr, error) {
	select {
	case reply := <-p.replies:
		n := copy(data, reply.data)
		reply.copied <- struct{}{}
		return n, reply.source, reply.err
	case <-p.ctx.Done():
		return 0, netx.Addr{}, net.ErrClosed
	}
}

func (p *tunnelPackets) Close() error {
	p.cancel()
	var err error
	for _, socket := range p.sockets {
		if socket != nil {
			err = errors.Join(err, socket.Close())
		}
	}
	return err
}

// Stagger connection attempts so a lost handshake on one IP does not
// block every other address. Only the winning connection carries data.
func (r *tunnelResolver) dialTCP(ctx context.Context, dst netx.Addr) (net.Conn, error) {
	if dst.IP.IsValid() {
		return r.dial(ctx, "tcp", dst.String())
	}
	ips, err := r.lookup(ctx, dst.Host())
	if err != nil {
		return nil, err
	}
	if len(ips) == 1 {
		return r.dial(ctx, "tcp", netip.AddrPortFrom(ips[0], dst.Port).String())
	}
	attempts := make([]func(context.Context) (net.Conn, error), len(ips))
	for i, ip := range ips {
		attempts[i] = func(ctx context.Context) (net.Conn, error) {
			return r.dial(ctx, "tcp", netip.AddrPortFrom(ip, dst.Port).String())
		}
	}
	conn, _, err := netx.DialFirst(ctx, netx.DefaultDialStagger, attempts...)
	return conn, err
}
