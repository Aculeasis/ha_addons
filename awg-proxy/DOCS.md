# Configuration

In AmneziaVPN, share the VPN connection using **AmneziaWG native format** and save the `.conf` file. Use a separate VPN profile for each instance. [Amnezia export instructions](https://docs.amnezia.org/documentation/instructions/share-connection/)

Add the proxy settings as full-line comments anywhere in the profile. For example, append these lines after the existing `[Peer]` section.

```ini
#@awgp:bind_port = 5100
#@awgp:bind_address = 0.0.0.0
#@awgp:username = testuser
#@awgp:password = testpass
```

| Setting | Default | Description |
| --- | --- | --- |
| `bind_port` | Required | TCP listener and UDP relay port. Use a different port for each profile. |
| `bind_address` | `0.0.0.0` | Container IP to listen on. Use the default for Docker port publishing over IPv4. |
| `username`, `password` | Unset | Supply both to require SOCKS5 username/password authentication. Omit both for unauthenticated access. |
| `udp_relay_address` | Unspecified address | By default, clients use the same host as the TCP connection. For clients that require a concrete relay address, set this to a reachable IP of the Docker host or Home Assistant. |

VPN settings such as `AllowedIPs` still control which destinations the tunnel can reach. When a SOCKS5 client sends a hostname, the proxy queries the profile's `DNS` servers inside the tunnel. Use `DNS` with IP addresses for this feature. Numeric destinations also work with `DNS` omitted.

On a lossy connection, the proxy retries an unanswered DNS query after 500 ms. Each profile shares successful lookups between TCP and UDP and caches addresses for up to five minutes, subject to the shortest DNS TTL. For hosts with multiple addresses, the proxy tries the next address after 300 ms if the first TCP connection is still pending. Only the first successful connection carries application data.

The add-on reads profiles at startup. A bad profile or an occupied port logs an error under that file's name. Other profiles continue independently. Restart the add-on after editing the files. A container with zero working profiles stays up and waits for shutdown.

## Home Assistant

1. Install **AmneziaWG SOCKS5 Proxy** from this repository.
2. Put the files in the add-on's configuration directory, `/addon_configs/89e82855_awg-proxy/` for the published repository. Home Assistant mounts this read-only at `/config`.
3. In the **Network** section, enable the TCP and UDP entries for each profile. Use the profile's exact `bind_port` as the published number for both. The manifest offers ports `5100` through `5112`, all disabled initially.
4. Start the add-on and point your SOCKS5 client at the Home Assistant IP and the chosen port.
