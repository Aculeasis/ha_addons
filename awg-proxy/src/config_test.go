package main

import (
	"context"
	"io"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const nativeProfile = `[Interface]
PrivateKey = test-key
Address = 10.77.0.2/32, fd00::2/128
DNS = 10.77.0.1, fd00::1
MTU = 1320
I1 = <b 0xaaff><r 12>

[Peer]
PublicKey = test-peer-key
AllowedIPs = 0.0.0.0/0, ::/0
Endpoint = 192.0.2.1:51820
`

func TestParseProfile(t *testing.T) {
	input := nativeProfile + `#@awgp:bind_port = 5101
#@awgp:username = testuser
#@awgp:password = with=hash#and space
#@awgp:udp_relay_address = 198.51.100.1
`
	for _, lineEnding := range []string{"\n", "\r\n"} {
		p, err := parseProfile("\ufeff" + strings.ReplaceAll(input, "\n", lineEnding))
		if err != nil {
			t.Fatal(err)
		}
		if p.bind.String() != "0.0.0.0:5101" || p.relay.String() != "198.51.100.1" || p.username != "testuser" || p.password != "with=hash#and space" {
			t.Fatal("incorrect proxy settings")
		}
		if p.mtu != 1320 || len(p.addresses) != 2 || p.addresses[0].String() != "10.77.0.2" || p.addresses[1].String() != "fd00::2" || len(p.dns) != 2 {
			t.Fatal("incorrect netstack settings")
		}
		if !strings.Contains(p.wireConfig, "I1 = <b 0xaaff><r 12>") || strings.Contains(p.wireConfig, "#@awgp:") || strings.Contains(p.wireConfig, "Address =") {
			t.Fatal("incorrect configuration passed to awg")
		}
	}
}

func TestInvalidProxyOptions(t *testing.T) {
	for name, tc := range map[string]struct{ options, want string }{
		"absent":     {"", "bind_port"},
		"typo":       {"#awgp:bind_port = 5100", "bind_port"},
		"zero":       {"#@awgp:bind_port = 0", "bind_port"},
		"range":      {"#@awgp:bind_port = 65536", "bind_port"},
		"incomplete": {"#@awgp:bind_port = 5100\n#@awgp:password = dont-log-this", "username and password"},
		"duplicate":  {"#@awgp:bind_port = 5100\n#@awgp:bind_port = 5101", "duplicate bind_port"},
		"malformed":  {"#@awgp:password dont-log-this", "invalid proxy directive"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseProfile(nativeProfile + tc.options)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "dont-log-this") {
				t.Fatalf("expected a safe error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestRunProfilesKeepsGoodProfileRunning(t *testing.T) {
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"bad.conf":  nativeProfile,
		"good.conf": nativeProfile + "#@awgp:bind_port = 5100\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan netip.AddrPort, 1)
	stopped := make(chan struct{})
	go func() {
		runProfiles(ctx, dir, log.New(io.Discard, "", 0), func(ctx context.Context, p profile, _ *log.Logger) error {
			started <- p.bind
			<-ctx.Done()
			return nil
		})
		close(stopped)
	}()
	select {
	case addr := <-started:
		if addr.Port() != 5100 {
			t.Fatalf("unexpected proxy started on %s", addr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("valid profile did not start")
	}
	select {
	case <-stopped:
		t.Fatal("runner exited before shutdown")
	default:
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not stop")
	}
	if len(started) != 0 {
		t.Fatal("invalid profile started")
	}
}
