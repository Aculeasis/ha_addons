package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
)

// Matches RUNSTATEDIR in the awg tools build.
const awgSocketDir = "/tmp/awg-proxy/amneziawg"

func openTunnel(ctx context.Context, p profile, logger *log.Logger) (*device.Device, *netstack.Net, error) {
	tun, stack, err := netstack.CreateNetTUN(p.addresses, p.dns, p.mtu)
	if err != nil {
		return nil, nil, fmt.Errorf("create tunnel network stack: %w", err)
	}
	// Upstream diagnostics can contain values from the private configuration.
	status := &tunnelStatus{logger: logger, peers: make(map[*device.Peer]tunnelPeerStatus)}
	dev := device.NewDevice(tun, conn.NewDefaultBind(), &device.Logger{
		Verbosef: status.logf,
		Errorf:   device.DiscardLogf,
	})
	if err := configureTunnel(ctx, dev, p.wireConfig); err != nil {
		dev.Close()
		return nil, nil, err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, nil, fmt.Errorf("start tunnel: %w", err)
	}
	go status.watch(dev)
	return dev, stack, nil
}

func configureTunnel(ctx context.Context, dev *device.Device, config string) error {
	if err := os.MkdirAll(awgSocketDir, 0700); err != nil {
		return fmt.Errorf("create AWG runtime directory: %w", err)
	}
	// Reserve a unique interface name short enough for awg's IFNAMSIZ limit.
	nameFile, err := os.CreateTemp(awgSocketDir, "awg")
	if err != nil {
		return fmt.Errorf("reserve AWG socket name: %w", err)
	}
	nameFile.Close()
	defer os.Remove(nameFile.Name())
	name := filepath.Base(nameFile.Name())
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: nameFile.Name() + ".sock", Net: "unix"})
	if err != nil {
		return fmt.Errorf("open AWG configuration socket: %w", err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			client, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			dev.IpcHandle(client)
		}
	}()
	defer func() {
		listener.Close()
		<-closed
	}()

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/local/bin/awg", "setconf", name, "/dev/stdin")
	cmd.Env = append(os.Environ(), "WG_ENDPOINT_RESOLUTION_RETRIES=2")
	cmd.Stdin = strings.NewReader(config)
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("configure tunnel: %w", ctx.Err())
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return fmt.Errorf("run awg setconf: %w", err)
		}
		// Report known error categories without copying upstream lines into logs.
		if bytes.Contains(diagnostic.Bytes(), []byte("Unable to modify interface")) {
			return fmt.Errorf("AWG rejected the tunnel settings or could not open its UDP socket")
		}
		return fmt.Errorf("AWG could not parse the native profile (check keys, endpoint and AWG fields)")
	}
	return nil
}
