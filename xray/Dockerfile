ARG BUILD_FROM

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG XRAY_VERSION="26.12.22"

RUN apk add --no-cache git curl unzip
WORKDIR /src
RUN git clone --depth 1 --branch "v${XRAY_VERSION}" https://github.com/XTLS/Xray-core.git .

COPY patches/ /patches/
RUN git apply --check /patches/0001-socks-noauth-shared-udp.patch && \
    git apply /patches/0001-socks-noauth-shared-udp.patch && \
    go mod download

ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH="${TARGETARCH}" \
    go build -mod=readonly -trimpath -buildvcs=false \
    -ldflags="-s -w -buildid= -X github.com/xtls/xray-core/core.build=v${XRAY_VERSION}-ha-udp" \
    -o /out/xray ./main

# Keep the architecture-independent geodata from the same upstream release.
RUN curl -fsSL --retry 3 -o /tmp/xray.zip \
    "https://github.com/XTLS/Xray-core/releases/download/v${XRAY_VERSION}/Xray-linux-64.zip" && \
    unzip -j /tmp/xray.zip geoip.dat geosite.dat -d /out/assets && \
    rm -f /tmp/xray.zip

FROM $BUILD_FROM
LABEL org.opencontainers.image.source=https://github.com/Aculeasis/ha_addons

COPY --from=build /out/xray /usr/local/bin/xray
COPY --from=build /out/assets/ /usr/local/share/xray/
COPY --chmod=755 run.sh /etc/services.d/xray/run
