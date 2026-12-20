ARG BUILD_FROM=ghcr.io/home-assistant/amd64-base-debian:bookworm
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
      python3 \
      python3-paho-mqtt \
      python3-websocket \
      gcc \
      libc6-dev \
    && rm -rf /var/lib/apt/lists/*

COPY rootfs/ /

RUN gcc -O3 -shared -fPIC -Wall -Wextra \
      /opt/usbkiosk/udl_enc.c \
      -o /opt/usbkiosk/libudl_enc.so \
    && chmod +x /opt/usbkiosk/run.sh /opt/usbkiosk/usbkiosk.py \
    && apt-get purge -y --auto-remove gcc libc6-dev \
    && rm -rf /var/lib/apt/lists/*

CMD ["/opt/usbkiosk/run.sh"]
