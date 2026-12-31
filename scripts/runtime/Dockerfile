# The computer of a player for scripts/verify-runtime.sh. Its own python3 runs the
# driver. The program under test comes from outside and brings what it needs.
FROM debian:13-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979

RUN apt-get update \
    && apt-get install --yes --no-install-recommends \
        ca-certificates curl iproute2 openssl python3 python3-venv sudo \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --create-home --shell /bin/bash player \
    && echo 'player ALL=(ALL) NOPASSWD: ALL' >/etc/sudoers.d/player \
    && chmod 440 /etc/sudoers.d/player
