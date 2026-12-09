ARG BUILD_FROM=alpine:3.23

FROM golang:1.26-alpine AS build
RUN apk add --no-cache build-base git linux-headers

RUN git clone --depth 1 --branch v3.1.20260812 https://github.com/amnezia-vpn/amneziawg-tools.git /tmp/amneziawg-tools && \
    make -C /tmp/amneziawg-tools/src RUNSTATEDIR=/tmp/awg-proxy LDFLAGS=-static wg && \
    install -D -m 0755 /tmp/amneziawg-tools/src/wg /out/awg

WORKDIR /src
COPY src/go.mod src/go.sum ./
RUN go mod download
COPY src/*.go ./
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags='-s -w' -o /out/awg-proxy .

FROM ${BUILD_FROM}
LABEL org.opencontainers.image.source=https://github.com/Aculeasis/ha_addons
COPY --from=build /out/awg-proxy /out/awg /usr/local/bin/
ENTRYPOINT ["/usr/local/bin/awg-proxy"]
