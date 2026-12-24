package main

import (
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/device"
)

type tunnelPeerStatus struct {
	lastHandshake int64
	failedAt      int64
}

type tunnelStatus struct {
	logger *log.Logger
	mu     sync.Mutex
	peers  map[*device.Peer]tunnelPeerStatus
}

func (s *tunnelStatus) logf(format string, args ...any) {
	if format != "%s - Handshake did not complete after %d attempts, giving up" || len(args) != 2 {
		return
	}
	peer, ok := args[0].(*device.Peer)
	if !ok || peer == nil {
		return
	}
	at := time.Now().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.peers[peer]
	if at <= state.lastHandshake {
		return
	}
	failed := state.failedAt != 0
	state.failedAt = at
	s.peers[peer] = state
	if !failed {
		s.logger.Print("AWG: handshake timed out; no response from server")
	}
}

func (s *tunnelStatus) handshake(peer *device.Peer, at int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.peers[peer]
	if at <= state.lastHandshake {
		return
	}
	if state.lastHandshake == 0 {
		s.logger.Print("AWG: handshake successful")
	} else if state.failedAt != 0 && at > state.failedAt {
		s.logger.Print("AWG: connection restored")
	}
	state.lastHandshake = at
	if at > state.failedAt {
		state.failedAt = 0
	}
	s.peers[peer] = state
}

func (s *tunnelStatus) poll(dev *device.Device) {
	config, err := dev.IpcGet()
	if err != nil {
		return
	}
	var peer *device.Peer
	var seconds int64
	for _, line := range strings.Split(config, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "public_key":
			peer, seconds = nil, 0
			var publicKey device.NoisePublicKey
			if publicKey.FromHex(value) == nil {
				peer = dev.LookupPeer(publicKey)
			}
		case "last_handshake_time_sec":
			seconds, _ = strconv.ParseInt(value, 10, 64)
		case "last_handshake_time_nsec":
			nanos, err := strconv.ParseInt(value, 10, 64)
			if err == nil && seconds > 0 && peer != nil {
				s.handshake(peer, seconds*int64(time.Second)+nanos)
			}
		}
	}
}

func (s *tunnelStatus) watch(dev *device.Device) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-dev.Wait():
			return
		case <-ticker.C:
			s.poll(dev)
		}
	}
}
