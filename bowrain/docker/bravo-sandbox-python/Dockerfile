# Bravo runs Python as sandbox with a read-only root filesystem and a
# writable tmpfs at /workspace. Cache the libraries separately so every
# image build can refresh the Alpine packages.
FROM python:3.13-alpine@sha256:2dafa4c95926379dcc636436837cce19e084c7c42cf65f141e011529febca06e AS libraries

# The sandbox imports these libraries without a package installer.
RUN pip install --no-cache-dir \
    polib==1.2.0 \
    babel==2.19.0 \
    lxml==6.2.1 \
    pyyaml==6.0.5 \
    toml==0.10.2 \
    && rm -rf /root/.cache \
    && python3 -m pip uninstall -y pip

FROM libraries AS runtime
RUN apk upgrade --no-cache && adduser -D -g "" -h /workspace sandbox
USER sandbox
WORKDIR /workspace
