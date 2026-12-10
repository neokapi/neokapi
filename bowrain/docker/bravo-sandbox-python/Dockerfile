# Sandbox image for @bravo Python code execution.
# Minimal Python runtime with common localization libraries pre-installed.
# The container runs with a read-only root filesystem; /workspace is the
# only writable mount (tmpfs, noexec).
#
# Build: docker build -t ghcr.io/neokapi/bravo-sandbox-python:latest -f bowrain/docker/bravo-sandbox-python/Dockerfile .

# Alpine: the Debian base carries util-linux and systemd findings with no
# fixed version. Each build takes Alpine's security fixes.
FROM python:3.13-alpine
RUN apk upgrade --no-cache

# Install localization-relevant libraries, then pip itself, which a sandbox
# never runs and whose vendored packages carry findings of their own.
RUN pip install --no-cache-dir \
    polib==1.2.0 \
    babel==2.16.0 \
    lxml==6.1.0 \
    pyyaml==6.0.2 \
    toml==0.10.2 \
    && rm -rf /root/.cache \
    && python3 -m pip uninstall -y pip

# Non-root user for additional isolation.
RUN adduser -D -g "" -h /workspace sandbox
USER sandbox
WORKDIR /workspace
