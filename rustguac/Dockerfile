# Supervisor 2026.04+ no longer passes BUILD_FROM: name the base explicitly.
# debian:trixie-slim publishes linux/amd64 and linux/arm64 under one tag, so
# this covers both `arch:` entries with no build.yaml. It is the same base the
# rustguac project's own image uses; its guacd and the rustguac binary are
# built against Debian 13 (glibc), so the Alpine-based guacamole/guacd image
# cannot be combined with them.
#
# Nothing is compiled here. The only artefact is the project's prebuilt
# release tarball (rustguac binary, static UI, and the matching guacd with its
# protocol libraries), pinned by version and sha256 per architecture.
FROM debian:trixie-slim

ARG RUSTGUAC_VERSION=1.15.3
ARG RUSTGUAC_SHA256_AMD64=fc97aca2fe8bc7f756c6f9f89616ec2b42f3a20b263c0ab278d2913ee8b10a09
ARG RUSTGUAC_SHA256_ARM64=7a4487926bd7adc1e8963a9e9af0cef184e5659942a8add84cb614a410565a95

# Runtime libraries for guacd (the list from rustguac's own image, minus the
# Chromium/Xvnc/ghostscript parts used only for web and VDI sessions), plus
# nginx (ingress front), python3 (tiny launcher), openssh-client (RDP
# credential broker), jq, curl, tini.
RUN apt-get update && apt-get install -y --no-install-recommends \
        libcairo2 libjpeg62-turbo libpng16-16t64 libwebp7 \
        libssh2-1 libssl3t64 libvncclient1 \
        libpango-1.0-0 libpulse0 \
        libspice-client-glib-2.0-8 \
        libavcodec61 libavformat61 libavutil59 libswscale8 \
        libtelnet2 libwebsockets19t64 \
        libfreerdp3-3 libfreerdp-client3-3 libwinpr3-3 \
        ca-certificates curl jq tini nginx python3 util-linux openssh-client \
    && rm -rf /var/lib/apt/lists/* \
    && rm -f /etc/nginx/sites-enabled/default

RUN set -eu; \
    arch="$(dpkg --print-architecture)"; \
    case "$arch" in \
        amd64) sha="$RUSTGUAC_SHA256_AMD64" ;; \
        arm64) sha="$RUSTGUAC_SHA256_ARM64" ;; \
        *) echo "unsupported architecture $arch" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /tmp/rg.tgz \
        "https://github.com/sol1/rustguac/releases/download/v${RUSTGUAC_VERSION}/rustguac-${RUSTGUAC_VERSION}-linux-${arch}.tar.gz"; \
    echo "${sha}  /tmp/rg.tgz" | sha256sum -c -; \
    mkdir -p /opt/rustguac; \
    tar -xzf /tmp/rg.tgz -C /opt/rustguac --strip-components=1 \
        --exclude='*/install.sh' --exclude='*/systemd' --exclude='*/scripts' \
        --exclude='*/config.toml.default'; \
    rm /tmp/rg.tgz; \
    echo /opt/rustguac/lib > /etc/ld.so.conf.d/rustguac.conf; ldconfig; \
    ldd /opt/rustguac/sbin/guacd /opt/rustguac/bin/rustguac | { ! grep 'not found'; }; \
    groupadd -r rustguac; useradd -r -g rustguac -d /nonexistent -s /usr/sbin/nologin rustguac

# On a Mac, Guacamole's keyboard sends BOTH Option keys as AltGr (its
# altIsTypableOnly quirk), so the remote side never sees Alt, and Option+Enter
# arrives as plain Enter. Build a second copy of Keyboard.js that converts only
# right Option (Alt_R, 0xFFEA) to AltGr, so left Option is a real Alt (Meta in a
# terminal) and right Option still types AltGr characters. run.sh installs one
# of the two at start (option mac_left_option_as_alt). Fail the build if
# upstream changes the line.
RUN set -eu; d=/opt/rustguac/static/guac; \
    old='(this.keysym === 0xFFE9 || this.keysym === 0xFFEA)'; \
    grep -qF "$old" "$d/Keyboard.js"; \
    cp -p "$d/Keyboard.js" /opt/rustguac/Keyboard.js.upstream; \
    sed 's/(this\.keysym === 0xFFE9 || this\.keysym === 0xFFEA)/(this.keysym === 0xFFEA)/' \
        "$d/Keyboard.js" > /opt/rustguac/Keyboard.js.leftalt; \
    ! grep -qF "$old" /opt/rustguac/Keyboard.js.leftalt; \
    grep -qF 'altIsTypableOnly && (this.keysym === 0xFFEA)' /opt/rustguac/Keyboard.js.leftalt

COPY rootfs/ /
RUN chmod a+x /run.sh /opt/launcher/launcher.py

ENV RUST_LOG=info
CMD ["/usr/bin/tini", "--", "/run.sh"]
