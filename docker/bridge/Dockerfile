# Proton Mail Bridge, headless, for running beside mail-mcp in the same pod.
#
# Installs Proton's official Bridge .deb at a pinned version, checked against a pinned
# sha256 and Proton's detached signature. Proton ships Linux Bridge for amd64 only, so
# this image is linux/amd64 only. Build from the repository root:
#   docker buildx build --platform linux/amd64 -f docker/bridge/Dockerfile -t mail-mcp-bridge .
#
# All state (vault, config, cache, GPG key, pass store) lives under /data, owned by
# uid/gid 10001. See docs/setup.md, "Container images".

ARG DEBIAN_IMAGE=debian:13-slim

FROM ${DEBIAN_IMAGE} AS fetch
ARG TARGETARCH
# Bump all three together: version and sha256 from
# https://proton.me/download/current_version_linux.json and the deb itself.
ARG BRIDGE_VERSION=3.27.2
ARG BRIDGE_SHA256=cf08332dcc4a332c3592476855e2007e6daadbcdac11fab6af83470a3255a8dc
# Primary key of "Proton Technologies AG (ProtonMail Bridge developers) <bridge@protonmail.ch>".
ARG BRIDGE_SIGNING_FPR=D51E64D3E63EDC3EEF7864CEE2C75D68E6234B07
RUN if [ "$TARGETARCH" != "amd64" ]; then \
      echo "Proton ships Bridge for linux/amd64 only (got $TARGETARCH)" >&2; exit 1; \
    fi
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl gpg gpg-agent \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /fetch
RUN set -eu; \
    deb="protonmail-bridge_${BRIDGE_VERSION}-1_amd64.deb"; \
    curl -fsSL -o bridge.deb "https://proton.me/download/bridge/${deb}"; \
    curl -fsSL -o bridge.deb.sig "https://proton.me/download/bridge/${deb}.sig"; \
    curl -fsSL -o bridge_pubkey.gpg "https://proton.me/download/bridge/bridge_pubkey.gpg"; \
    echo "${BRIDGE_SHA256}  bridge.deb" | sha256sum -c -; \
    export GNUPGHOME="$(mktemp -d)"; \
    gpg --batch --quiet --import bridge_pubkey.gpg; \
    gpg --batch --status-fd 1 --verify bridge.deb.sig bridge.deb > verify.status 2>/dev/null; \
    grep -Eq "^\[GNUPG:\] VALIDSIG .* ${BRIDGE_SIGNING_FPR}\$" verify.status \
      || { echo "bridge.deb is not signed by ${BRIDGE_SIGNING_FPR}" >&2; cat verify.status >&2; exit 1; }

FROM ${DEBIAN_IMAGE}
ARG BRIDGE_UID=10001
ARG BRIDGE_GID=10001
COPY --from=fetch /fetch/bridge.deb /tmp/bridge.deb
# The .deb pulls in the GUI's shared libraries as dependencies; the headless binary is
# what runs. pass + gnupg are Bridge's keychain; tini reaps and forwards signals.
RUN apt-get update \
 && apt-get install -y --no-install-recommends /tmp/bridge.deb ca-certificates pass gnupg tini \
 && rm -rf /var/lib/apt/lists/* /tmp/bridge.deb \
 && groupadd --gid "${BRIDGE_GID}" bridge \
 && useradd --uid "${BRIDGE_UID}" --gid "${BRIDGE_GID}" --home-dir /data --no-create-home --shell /usr/sbin/nologin bridge \
 && mkdir -p /data \
 && chown "${BRIDGE_UID}:${BRIDGE_GID}" /data \
 && chmod 700 /data

COPY docker/bridge/entrypoint.sh /usr/local/bin/bridge-entrypoint

ENV HOME=/data \
    XDG_CONFIG_HOME=/data/config \
    XDG_DATA_HOME=/data/data \
    XDG_CACHE_HOME=/data/cache \
    GNUPGHOME=/data/gnupg \
    PASSWORD_STORE_DIR=/data/password-store

USER ${BRIDGE_UID}:${BRIDGE_GID}
VOLUME ["/data"]
WORKDIR /data
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/bridge-entrypoint"]
