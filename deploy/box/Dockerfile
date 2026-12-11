FROM docker.io/library/debian:stable-slim@sha256:a64d9dbf633e2a2503afac76be521dc25d9b5765150b30d31a3914d4ae969cab

ARG TARGETARCH

RUN apt-get update \
    && apt-get install -y --no-install-recommends git ca-certificates \
    && rm -rf /var/lib/apt/lists \
    && useradd --create-home --uid 10001 --shell /usr/sbin/nologin dalgona \
    && mkdir -p /data/workspace /data/home \
    && chown -R dalgona:dalgona /data \
    && ln -s /data/workspace /workspace

COPY --chown=dalgona:dalgona dist/dalgona-linux-${TARGETARCH} /usr/local/bin/dalgona
COPY LICENSE.md THIRD_PARTY_NOTICES.md /usr/local/share/doc/dalgona/

USER dalgona
EXPOSE 7438
ENTRYPOINT ["/usr/local/bin/dalgona", "exec-server", "--listen", "ws://0.0.0.0:7438", "--root", "/workspace", "--data", "/data"]
