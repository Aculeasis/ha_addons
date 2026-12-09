package main

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/amnezia-vpn/amneziawg-go/v3/device"
)

const proxyPrefix = "#@awgp:"

type profile struct {
	bind       netip.AddrPort
	relay      netip.Addr
	username   string
	password   string
	addresses  []netip.Addr
	dns        []netip.Addr
	mtu        int
	wireConfig string
}

func parseProfile(contents string) (profile, error) {
	var p profile
	if strings.ContainsRune(contents, '\x00') {
		return p, fmt.Errorf("profile contains a NUL byte")
	}
	p.mtu = device.DefaultMTU
	var wire strings.Builder
	var section string
	var hasInterface, hasPrivateKey, hasPeer bool
	options := make(map[string]string)

	for i, raw := range strings.Split(strings.TrimPrefix(contents, "\ufeff"), "\n") {
		line := strings.TrimSpace(raw)
		if option, ok := strings.CutPrefix(line, proxyPrefix); ok {
			key, value, found := strings.Cut(option, "=")
			key = strings.TrimSpace(key)
			if !found || !isProxyOption(key) {
				return p, fmt.Errorf("line %d: invalid proxy directive", i+1)
			}
			if _, exists := options[key]; exists {
				return p, fmt.Errorf("line %d: duplicate %s", i+1, key)
			}
			options[key] = strings.TrimSpace(value)
			continue
		}

		setting, _, _ := strings.Cut(line, "#")
		setting = strings.TrimSpace(setting)
		switch strings.ToLower(setting) {
		case "[interface]":
			if hasInterface || hasPeer {
				return p, fmt.Errorf("line %d: expected one [Interface] before [Peer]", i+1)
			}
			hasInterface, section = true, "interface"
		case "[peer]":
			if !hasInterface {
				return p, fmt.Errorf("line %d: [Peer] requires [Interface] first", i+1)
			}
			hasPeer, section = true, "peer"
		}
		if section == "interface" {
			key, value, found := strings.Cut(setting, "=")
			if found {
				consumed, err := p.parseInterfaceSetting(strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value))
				if err != nil {
					return p, fmt.Errorf("line %d: %w", i+1, err)
				}
				if consumed {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(key), "PrivateKey") && strings.TrimSpace(value) != "" {
					hasPrivateKey = true
				}
			}
		}
		wire.WriteString(line)
		wire.WriteByte('\n')
	}
	if err := p.applyProxyOptions(options); err != nil {
		return p, err
	}
	if len(p.addresses) == 0 || !hasPrivateKey || !hasPeer {
		return p, fmt.Errorf("native profile requires Address, PrivateKey and at least one [Peer]")
	}
	p.wireConfig = wire.String()
	return p, nil
}

func isProxyOption(key string) bool {
	switch key {
	case "bind_port", "bind_address", "username", "password", "udp_relay_address":
		return true
	}
	return false
}

func (p *profile) applyProxyOptions(options map[string]string) error {
	port, err := strconv.ParseUint(options["bind_port"], 10, 16)
	if err != nil || port == 0 {
		return fmt.Errorf("bind_port is required and must be an integer from 1 to 65535")
	}
	bind := netip.IPv4Unspecified()
	if value, exists := options["bind_address"]; exists {
		bind, err = parseIP(value)
		if err != nil {
			return fmt.Errorf("bind_address must be an IP address")
		}
	}
	p.bind = netip.AddrPortFrom(bind, uint16(port))
	if value, exists := options["udp_relay_address"]; exists {
		p.relay, err = parseIP(value)
		if err != nil || p.relay.IsUnspecified() {
			return fmt.Errorf("udp_relay_address must be a reachable IP address")
		}
	}
	p.username, p.password = options["username"], options["password"]
	if (p.username == "") != (p.password == "") || len(p.username) > 255 || len(p.password) > 255 {
		return fmt.Errorf("username and password must be supplied together, each 1 to 255 bytes")
	}
	return nil
}

func (p *profile) parseInterfaceSetting(key, value string) (bool, error) {
	switch key {
	case "address", "dns":
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if key == "address" && strings.Contains(part, "/") {
				prefix, err := netip.ParsePrefix(part)
				if err != nil {
					return true, fmt.Errorf("invalid tunnel Address")
				}
				part = prefix.Addr().String()
			}
			address, err := parseIP(part)
			if err != nil || address.IsUnspecified() {
				return true, fmt.Errorf("invalid tunnel %s address", key)
			}
			if key == "address" {
				p.addresses = append(p.addresses, address)
			} else {
				p.dns = append(p.dns, address)
			}
		}
	case "mtu":
		mtu, err := strconv.Atoi(value)
		if err != nil || mtu < 576 || mtu > device.MaxContentSize {
			return true, fmt.Errorf("invalid tunnel MTU")
		}
		p.mtu = mtu
	case "fwmark":
		return true, fmt.Errorf("FwMark requires kernel routing and is unsupported")
	default:
		return false, nil
	}
	return true, nil
}

func parseIP(value string) (netip.Addr, error) {
	address, err := netip.ParseAddr(value)
	if err != nil || address.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("invalid IP address")
	}
	return address.Unmap(), nil
}
