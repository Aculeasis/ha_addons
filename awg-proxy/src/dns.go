package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Each profile has its own resolver. dial only receives numeric addresses
// and always opens sockets inside that profile's tunnel.
type tunnelResolver struct {
	dial    func(context.Context, string, string) (net.Conn, error)
	servers []netip.Addr
	types   []dnsmessage.Type

	mu    sync.Mutex
	cache map[string]*dnsEntry
}

type dnsEntry struct {
	ready   chan struct{}
	ips     []netip.Addr
	expires time.Time
	err     error
}

func newResolver(p profile, dial func(context.Context, string, string) (net.Conn, error)) *tunnelResolver {
	r := &tunnelResolver{dial: dial, cache: make(map[string]*dnsEntry)}
	var families [2]bool
	for _, ip := range p.addresses {
		families[addressFamily(ip)] = true
	}
	for _, ip := range p.dns {
		if families[addressFamily(ip)] {
			r.servers = append(r.servers, ip)
		}
	}
	if families[1] {
		r.types = append(r.types, dnsmessage.TypeAAAA)
	}
	if families[0] {
		r.types = append(r.types, dnsmessage.TypeA)
	}
	return r
}

func (r *tunnelResolver) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if len(r.servers) == 0 {
		return nil, errors.New("no reachable DNS server configured for tunnel")
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || len(host) > 253 {
		return nil, errors.New("invalid DNS name")
	}

	// Share a pending query across simultaneous SOCKS connections. Never
	// retain failures or answers past their shortest TTL.
	r.mu.Lock()
	if hit := r.cache[host]; hit != nil {
		if hit.expires.IsZero() || time.Now().Before(hit.expires) {
			r.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-hit.ready:
				return hit.ips, hit.err
			}
		}
		delete(r.cache, host)
	}
	const maxEntries = 512
	if len(r.cache) >= maxEntries {
		// Evict one completed entry. Pending requests have no expiry yet.
		for k, item := range r.cache {
			if !item.expires.IsZero() {
				delete(r.cache, k)
				break
			}
		}
	}
	entry := &dnsEntry{ready: make(chan struct{})}
	if len(r.cache) < maxEntries {
		r.cache[host] = entry
	}
	r.mu.Unlock()

	ips, ttl, err := r.resolve(ctx, host)
	r.mu.Lock()
	entry.ips, entry.err, entry.expires = ips, err, time.Now().Add(ttl)
	if (err != nil || ttl == 0) && r.cache[host] == entry {
		delete(r.cache, host)
	}
	close(entry.ready)
	r.mu.Unlock()
	return ips, err
}

// Cache the combined result so a missing address family does not cause
// another lookup for every UDP packet. Give a slow family a short grace
// period once the other has an answer, and refresh partial results early.
func (r *tunnelResolver) resolve(ctx context.Context, host string) ([]netip.Addr, time.Duration, error) {
	if len(r.types) == 1 {
		return r.query(ctx, host, r.types[0])
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		ips []netip.Addr
		ttl time.Duration
		err error
	}
	var answers [2]result
	var once sync.Once
	var timer *time.Timer
	var wg sync.WaitGroup
	for i, typ := range r.types {
		wg.Go(func() {
			a := &answers[i]
			a.ips, a.ttl, a.err = r.query(ctx, host, typ)
			if a.err == nil {
				once.Do(func() { timer = time.AfterFunc(100*time.Millisecond, cancel) })
			}
		})
	}
	wg.Wait()
	if timer != nil {
		timer.Stop()
	}
	v6, v4 := answers[0], answers[1]
	if v6.err != nil && v4.err != nil {
		return nil, 0, errors.Join(v6.err, v4.err)
	}
	if v6.err != nil {
		return v4.ips, min(v4.ttl, 5*time.Second), nil
	}
	if v4.err != nil {
		return v6.ips, min(v6.ttl, 5*time.Second), nil
	}
	return slices.Concat(v6.ips, v4.ips), min(v6.ttl, v4.ttl), nil
}

func (r *tunnelResolver) query(ctx context.Context, host string, typ dnsmessage.Type) ([]netip.Addr, time.Duration, error) {
	name, err := dnsmessage.NewName(host + ".")
	if err != nil {
		return nil, 0, err
	}
	q := dnsmessage.Question{Name: name, Type: typ, Class: dnsmessage.ClassINET}
	// A lost UDP response should not cost five seconds on the first attempt.
	// Keep a longer last attempt for slow links and TCP fallback.
	for _, timeout := range []time.Duration{500 * time.Millisecond, time.Second, 5 * time.Second} {
		for _, server := range r.servers {
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			attempt, cancel := context.WithTimeout(ctx, timeout)
			var msg dnsmessage.Message
			msg, err = r.exchange(attempt, netip.AddrPortFrom(server, 53).String(), q)
			cancel()
			if err != nil {
				continue
			}
			switch msg.RCode {
			case dnsmessage.RCodeSuccess:
				return dnsAnswers(msg.Answers, q)
			case dnsmessage.RCodeNameError:
				return nil, 0, &net.DNSError{Name: host, Err: "no such host", IsNotFound: true}
			default:
				err = errors.New("DNS server returned an error")
			}
		}
	}
	return nil, 0, err
}

func (r *tunnelResolver) exchange(ctx context.Context, server string, q dnsmessage.Question) (dnsmessage.Message, error) {
	var id [2]byte
	rand.Read(id[:])
	req := dnsmessage.Message{Header: dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true}, Questions: []dnsmessage.Question{q}}
	var reply dnsmessage.Message
	wire, err := req.Pack()
	if err != nil {
		return reply, err
	}
	for _, network := range []string{"udp", "tcp"} {
		c, err := r.dial(ctx, network, server)
		if err != nil {
			return reply, err
		}
		stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()) })
		data, err := dnsRoundTrip(c, network, wire)
		stop()
		c.Close()
		if err != nil {
			return reply, err
		}
		var parser dnsmessage.Parser
		h, err := parser.Start(data)
		if err != nil || !h.Response || h.ID != req.ID || h.OpCode != req.OpCode {
			return reply, errors.New("unexpected DNS response")
		}
		if h.Truncated {
			continue
		}
		if err := reply.Unpack(data); err != nil {
			return reply, err
		}
		if len(reply.Questions) != 1 || reply.Questions[0].Type != q.Type || reply.Questions[0].Class != q.Class || !strings.EqualFold(reply.Questions[0].Name.String(), q.Name.String()) {
			return reply, errors.New("mismatched DNS question")
		}
		return reply, nil
	}
	return reply, errors.New("truncated DNS response over TCP")
}

func dnsRoundTrip(c net.Conn, network string, wire []byte) ([]byte, error) {
	if network == "udp" {
		if _, err := c.Write(wire); err != nil {
			return nil, err
		}
		buf := make([]byte, 512)
		n, err := c.Read(buf)
		return buf[:n], err
	}
	if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(wire))), wire...)); err != nil {
		return nil, err
	}
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return nil, err
	}
	buf := make([]byte, binary.BigEndian.Uint16(size[:]))
	_, err := io.ReadFull(c, buf)
	return buf, err
}

func dnsAnswers(answers []dnsmessage.Resource, q dnsmessage.Question) ([]netip.Addr, time.Duration, error) {
	name := q.Name.String()
	ttl := 5 * time.Minute
	var ips []netip.Addr
	// Only follow aliases for the requested name. Records can be unordered.
	for range 16 {
		next := ""
		for _, rr := range answers {
			if rr.Header.Class != q.Class || !strings.EqualFold(rr.Header.Name.String(), name) {
				continue
			}
			switch data := rr.Body.(type) {
			case *dnsmessage.CNAMEResource:
				next = data.CNAME.String()
			case *dnsmessage.AResource:
				if q.Type != dnsmessage.TypeA {
					continue
				}
				ips = append(ips, netip.AddrFrom4(data.A))
			case *dnsmessage.AAAAResource:
				if q.Type != dnsmessage.TypeAAAA {
					continue
				}
				ips = append(ips, netip.AddrFrom16(data.AAAA))
			default:
				continue
			}
			ttl = min(ttl, time.Duration(rr.Header.TTL)*time.Second)
		}
		if len(ips) > 0 {
			return ips, ttl, nil
		}
		if next == "" {
			break
		}
		name = next
	}
	return nil, 0, &net.DNSError{Name: q.Name.String(), Err: "no address for name", IsNotFound: true}
}
