package main

import (
	"bytes"
	"context"
	"log"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn/bindtest"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
)

func TestTunnelStatusTransitions(t *testing.T) {
	var output bytes.Buffer
	s := &tunnelStatus{logger: log.New(&output, `["home.conf"] `, 0), peers: make(map[*device.Peer]tunnelPeerStatus)}
	peer := new(device.Peer)
	check := func(want string) {
		t.Helper()
		if want != "" {
			want = `["home.conf"] ` + want + "\n"
		}
		if got := output.String(); got != want {
			t.Fatalf("log = %q, want %q", got, want)
		}
		output.Reset()
	}

	s.logf("private_key=%s", "do-not-log")
	s.logf("%v - Received handshake response", peer)
	s.logf("%s - Handshake did not complete after %d seconds, retrying (try %d)", peer, 5, 2)
	check("")
	s.handshake(peer, 1)
	check("AWG: handshake successful")
	s.handshake(peer, 1)
	s.handshake(peer, 2)
	check("")
	s.logf("%s - Handshake did not complete after %d attempts, giving up", peer, 20)
	check("AWG: handshake timed out; no response from server")
	s.logf("%s - Handshake did not complete after %d attempts, giving up", peer, 20)
	s.handshake(peer, 2)
	s.handshake(peer, 3)
	check("")
	s.handshake(peer, time.Now().UnixNano())
	check("AWG: connection restored")
	s.handshake(peer, time.Now().UnixNano())
	check("")
	s.logf("%s - Handshake did not complete after %d attempts, giving up", peer, 20)
	check("AWG: handshake timed out; no response from server")
}

func TestTunnelStatusFirstSuccessAfterTimeout(t *testing.T) {
	var output bytes.Buffer
	s := &tunnelStatus{logger: log.New(&output, "", 0), peers: make(map[*device.Peer]tunnelPeerStatus)}
	peer := new(device.Peer)
	s.logf("%s - Handshake did not complete after %d attempts, giving up", peer, 20)
	s.handshake(peer, time.Now().UnixNano())
	if got, want := output.String(), "AWG: handshake timed out; no response from server\nAWG: handshake successful\n"; got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}

func TestTunnelStatusConcurrentPeers(t *testing.T) {
	var output bytes.Buffer
	s := &tunnelStatus{logger: log.New(&output, "", 0), peers: make(map[*device.Peer]tunnelPeerStatus)}
	peers := []*device.Peer{new(device.Peer), new(device.Peer)}
	var workers sync.WaitGroup
	for range 20 {
		for _, peer := range peers {
			workers.Go(func() {
				s.logf("%s - Handshake did not complete after %d attempts, giving up", peer, 20)
			})
		}
	}
	workers.Wait()
	want := "AWG: handshake timed out; no response from server\nAWG: handshake timed out; no response from server\n"
	if got := output.String(); got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
	output.Reset()
	s.handshake(peers[0], time.Now().UnixNano())
	s.logf("%s - Handshake did not complete after %d attempts, giving up", peers[1], 20)
	if got, want := output.String(), "AWG: handshake successful\n"; got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}

type tunnelTestLog chan string

func (l tunnelTestLog) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

func TestTunnelStatusNativeTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	output := make(tunnelTestLog, 4)
	s := &tunnelStatus{logger: log.New(output, "", 0), peers: make(map[*device.Peer]tunnelPeerStatus)}
	failures := make(chan struct{}, 2)
	logger := &device.Logger{
		Verbosef: func(format string, args ...any) {
			s.logf(format, args...)
			if format == "%s - Handshake did not complete after %d attempts, giving up" {
				failures <- struct{}{}
			}
		},
		Errorf: device.DiscardLogf,
	}
	clientIPs := []netip.Addr{netip.MustParseAddr("10.78.0.2")}
	peerIPs := []netip.Addr{netip.MustParseAddr("10.78.0.1")}
	binds := bindtest.NewChannelBinds()
	client, _, clientKey := testTunnel(t, clientIPs, nil, binds[0], logger)
	peer, _, peerKey := testTunnel(t, peerIPs, nil, binds[1], device.NewLogger(device.LogLevelSilent, ""))
	if err := client.IpcSet("rekey_timeout=1\nmax_handshake_attempts=1\n"); err != nil {
		t.Fatal(err)
	}
	setPeer(t, client, peerKey, 1, peerIPs)
	var publicKey device.NoisePublicKey
	copy(publicKey[:], peerKey.Bytes())
	clientPeer := client.LookupPeer(publicKey)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.watch(client)
	}()
	t.Cleanup(func() {
		client.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("status watcher did not stop")
		}
	})
	for attempt := range 2 {
		clientPeer.SendKeepalive()
		select {
		case <-failures:
		case <-ctx.Done():
			t.Fatal("AWG did not finish its handshake retries")
		}
		if attempt == 0 {
			select {
			case got := <-output:
				if got != "AWG: handshake timed out; no response from server\n" {
					t.Fatalf("unexpected log: %q", got)
				}
			case <-ctx.Done():
				t.Fatal("handshake timeout was not logged")
			}
		}
		select {
		case got := <-output:
			t.Fatalf("unexpected repeated log: %q", got)
		default:
		}
	}
	setPeer(t, peer, clientKey, 2, clientIPs)
	clientPeer.SendKeepalive()
	select {
	case got := <-output:
		if got != "AWG: handshake successful\n" {
			t.Fatalf("unexpected log: %q", got)
		}
	case <-ctx.Done():
		t.Fatal("successful handshake was not logged")
	}
}
