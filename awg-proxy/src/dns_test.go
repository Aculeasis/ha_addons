package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/djylb/netx"
	"golang.org/x/net/dns/dnsmessage"
)

var testIPv4 = netip.MustParseAddr("192.0.2.1")

func testResolver(dial func(context.Context, string, string) (net.Conn, error)) *tunnelResolver {
	return newResolver(profile{addresses: []netip.Addr{testIPv4}, dns: []netip.Addr{testIPv4}}, dial)
}

func aRecord(name dnsmessage.Name, ttl uint32) dnsmessage.Resource {
	return dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: name, Class: dnsmessage.ClassINET, TTL: ttl},
		Body:   &dnsmessage.AResource{A: testIPv4.As4()},
	}
}

// A pipe stands in for a connected tunnel socket. Returning false simulates loss.
func dnsPipe(t *testing.T, network string, answer func(*dnsmessage.Message) bool) net.Conn {
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		buf := make([]byte, 512)
		if network == "tcp" {
			if _, err := io.ReadFull(server, buf[:2]); err != nil {
				t.Error(err)
				return
			}
			buf = buf[:binary.BigEndian.Uint16(buf)]
		}
		n, err := server.Read(buf)
		var m dnsmessage.Message
		if err != nil || m.Unpack(buf[:n]) != nil {
			t.Error("invalid query")
			return
		}
		m.Response = true
		if !answer(&m) {
			io.Copy(io.Discard, server)
			return
		}
		data, err := m.Pack()
		if err != nil {
			t.Error(err)
			return
		}
		if network == "tcp" {
			data = append(binary.BigEndian.AppendUint16(nil, uint16(len(data))), data...)
		}
		server.Write(data)
	}()
	return client
}

func TestDNSRetryCoalescingAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		r := testResolver(func(ctx context.Context, network, server string) (net.Conn, error) {
			n := calls.Add(1)
			want := "192.0.2.1:53"
			if n == 2 {
				want = "192.0.2.2:53"
			}
			if network != "udp" || server != want {
				t.Errorf("attempt %d via %s %s", n, network, server)
			}
			return dnsPipe(t, network, func(m *dnsmessage.Message) bool {
				if n == 1 {
					return false
				}
				m.Answers = []dnsmessage.Resource{aRecord(m.Questions[0].Name, 2)}
				return true
			}), nil
		})
		r.servers = append(r.servers, netip.MustParseAddr("192.0.2.2"))
		check := func(host string) {
			got, err := r.lookup(t.Context(), host)
			if err != nil || !slices.Equal(got, []netip.Addr{testIPv4}) {
				t.Errorf("lookup %v, %v", got, err)
			}
		}
		start := time.Now()
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() { check("site.test") })
		}
		wg.Wait()
		if elapsed := time.Since(start); elapsed != 500*time.Millisecond {
			t.Fatalf("retry took %s", elapsed)
		}
		time.Sleep(time.Second)
		check("SITE.TEST.")
		if calls.Load() != 2 {
			t.Fatal("cache miss or duplicate simultaneous queries")
		}
		time.Sleep(time.Second)
		check("site.test")
		if calls.Load() != 3 {
			t.Fatal("used expired answer")
		}
	})
}

func TestDNSTruncatedAndZeroTTL(t *testing.T) {
	var networks []string
	r := testResolver(func(ctx context.Context, network, addr string) (net.Conn, error) {
		networks = append(networks, network)
		return dnsPipe(t, network, func(m *dnsmessage.Message) bool {
			if network == "udp" {
				m.Truncated = true
			} else {
				m.Answers = []dnsmessage.Resource{aRecord(m.Questions[0].Name, 0)}
			}
			return true
		}), nil
	})
	for range 2 {
		if _, err := r.lookup(t.Context(), "site.test"); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(networks, []string{"udp", "tcp", "udp", "tcp"}) {
		t.Fatalf("unexpected queries %v", networks)
	}
}

func TestDNSAliasTTL(t *testing.T) {
	q := dnsmessage.Question{Name: dnsmessage.MustNewName("site.test."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
	alias := dnsmessage.MustNewName("alias.test.")
	rr := []dnsmessage.Resource{
		aRecord(dnsmessage.MustNewName("other.test."), 0),
		aRecord(alias, 120),
		{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 10}, Body: &dnsmessage.CNAMEResource{CNAME: alias}},
	}
	got, ttl, err := dnsAnswers(rr, q)
	if err != nil || ttl != 10*time.Second || !slices.Equal(got, []netip.Addr{testIPv4}) {
		t.Fatalf("got %v ttl %s err %v", got, ttl, err)
	}
}

func TestDNSFailureAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls int
		r := testResolver(func(ctx context.Context, network, addr string) (net.Conn, error) {
			calls++
			attempt := calls
			return dnsPipe(t, network, func(m *dnsmessage.Message) bool {
				if attempt == 1 {
					return false
				}
				if attempt == 2 {
					m.RCode = dnsmessage.RCodeNameError
					return true
				}
				m.Answers = []dnsmessage.Resource{aRecord(m.Questions[0].Name, 60)}
				return true
			}), nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, err := r.lookup(ctx, "host.test"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if _, err := r.lookup(t.Context(), "host.test"); err == nil || calls != 2 {
			t.Fatalf("NXDOMAIN: calls=%d err=%v", calls, err)
		}
		if _, err := r.lookup(t.Context(), "host.test"); err != nil || calls != 3 {
			t.Fatalf("cached a failure: calls=%d err=%v", calls, err)
		}
	})
}

func TestNumericTCPWithoutDNS(t *testing.T) {
	c, peer := net.Pipe()
	defer peer.Close()
	r := newResolver(profile{}, func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != "192.0.2.1:443" {
			t.Fatalf("unexpected dial %s %s", network, addr)
		}
		return c, nil
	})
	if _, err := r.dialTCP(t.Context(), netx.HostAddr("site.test", 443)); err == nil {
		t.Fatal("resolved without DNS")
	}
	got, err := r.dialTCP(t.Context(), netx.Addr{IP: testIPv4, Port: 443})
	if err != nil {
		t.Fatal(err)
	}
	got.Close()
}

func TestTCPAlternateAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		blocked := make(chan struct{})
		c, peer := net.Pipe()
		defer peer.Close()
		r := testResolver(func(ctx context.Context, network, addr string) (net.Conn, error) {
			switch addr {
			case "192.0.2.1:53":
				return dnsPipe(t, network, func(m *dnsmessage.Message) bool {
					first := aRecord(m.Questions[0].Name, 60)
					second := aRecord(m.Questions[0].Name, 60)
					second.Body = &dnsmessage.AResource{A: [4]byte{192, 0, 2, 2}}
					m.Answers = []dnsmessage.Resource{first, second}
					return true
				}), nil
			case "192.0.2.1:443":
				<-ctx.Done()
				close(blocked)
				return nil, ctx.Err()
			case "192.0.2.2:443":
				return c, nil
			}
			return nil, errors.New("unexpected address")
		})
		start := time.Now()
		got, err := r.dialTCP(t.Context(), netx.HostAddr("site.test", 443))
		if err != nil {
			t.Fatal(err)
		}
		got.Close()
		<-blocked
		if elapsed := time.Since(start); elapsed != netx.DefaultDialStagger {
			t.Fatal(elapsed)
		}
	})
}

func TestDNSMissingIPv6DoesNotBlockIPv4(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		r := newResolver(profile{addresses: []netip.Addr{testIPv4, netip.MustParseAddr("2001:db8::1")}, dns: []netip.Addr{testIPv4}}, func(ctx context.Context, network, addr string) (net.Conn, error) {
			calls.Add(1)
			return dnsPipe(t, network, func(m *dnsmessage.Message) bool {
				if m.Questions[0].Type == dnsmessage.TypeAAAA {
					return false
				}
				m.Answers = []dnsmessage.Resource{aRecord(m.Questions[0].Name, 60)}
				return true
			}), nil
		})
		start := time.Now()
		for range 2 {
			got, err := r.lookup(t.Context(), "site.test")
			if err != nil || !slices.Equal(got, []netip.Addr{testIPv4}) {
				t.Fatalf("lookup %v, %v", got, err)
			}
		}
		if calls.Load() != 2 || time.Since(start) > 200*time.Millisecond {
			t.Fatalf("%d queries in %s", calls.Load(), time.Since(start))
		}
	})
}

func TestDNSRejectsMismatchedReplies(t *testing.T) {
	var calls int
	r := testResolver(func(ctx context.Context, network, addr string) (net.Conn, error) {
		calls++
		attempt := calls
		return dnsPipe(t, network, func(m *dnsmessage.Message) bool {
			m.Answers = []dnsmessage.Resource{aRecord(m.Questions[0].Name, 60)}
			switch attempt {
			case 1:
				m.ID++
			case 2:
				m.Questions[0].Name = dnsmessage.MustNewName("unrelated.test.")
			}
			return true
		}), nil
	})
	ips, err := r.lookup(t.Context(), "site.test")
	if err != nil || calls != 3 || !slices.Equal(ips, []netip.Addr{testIPv4}) {
		t.Fatalf("got %v after %d queries: %v", ips, calls, err)
	}
}
