ARG BUILD_FROM=ghcr.io/home-assistant/amd64-base-debian:bookworm

FROM golang:1.26-bookworm AS builder

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      libusb-1.0-0-dev \
      libx11-dev \
      libxtst-dev \
      pkg-config \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=1 go build -ldflags="-s -w" -o /usbkiosk ./cmd/usbkiosk

FROM ${BUILD_FROM}

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      chromium \
      xvfb \
      unclutter \
      libusb-1.0-0 \
      libx11-6 \
      libxtst6 \
      fonts-dejavu-core \
      fonts-noto-color-emoji \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /usbkiosk /usr/local/bin/usbkiosk
COPY rootfs/ /
RUN chmod +x /opt/usbkiosk/run.sh /usr/local/bin/usbkiosk

CMD ["/opt/usbkiosk/run.sh"]
