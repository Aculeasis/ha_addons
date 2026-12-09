# awg-proxy

A Home Assistant add-on that exposes each AmneziaWG profile as a separate SOCKS5 proxy. Each proxy uses the same published port number for TCP and UDP. The tunnel runs in userspace on Linux `amd64` and `arm64` with Docker's bridge network.

Export an **AmneziaWG native format** `.conf`, add a `#@awgp:bind_port` comment, and place the file in the add-on's configuration directory. Enable the matching TCP and UDP entries in the Home Assistant **Network** settings. See [configuration instructions](DOCS.md).
