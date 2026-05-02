# OpenClaw E2E: systemd + Node.js 22 base image
# Build: docker build -t openclaw-e2e-systemd-node -f scripts/docker/Dockerfile .
# Run:   docker run -d --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw openclaw-e2e-systemd-node

FROM ubuntu:22.04

ENV container=docker
ENV DEBIAN_FRONTEND=noninteractive
ENV NODE_VERSION=22

# Install systemd and base dependencies
RUN apt-get update && apt-get install -y \
    systemd systemd-sysv \
    curl ca-certificates git build-essential python3 \
    && rm -rf /var/lib/apt/lists/*

# Configure systemd for container
RUN cd /lib/systemd/system/sysinit.target.wants/ \
    && ls | grep -v systemd-tmpfiles-setup | xargs rm -f \
    && rm -f /lib/systemd/system/multi-user.target.wants/* \
    && rm -f /etc/systemd/system/*.wants/* \
    && rm -f /lib/systemd/system/local-fs.target.wants/* \
    && rm -f /lib/systemd/system/sockets.target.wants/*udev* \
    && rm -f /lib/systemd/system/sockets.target.wants/*initctl* \
    && rm -f /lib/systemd/system/basic.target.wants/* \
    && rm -f /lib/systemd/system/anaconda.target.wants/*

VOLUME ["/sys/fs/cgroup", "/tmp", "/run"]

# Install Node.js 22 via NodeSource
RUN curl -fsSL https://deb.nodesource.com/setup_22.x | bash - \
    && apt-get install -y nodejs \
    && rm -rf /var/lib/apt/lists/*

# Enable corepack for pnpm
RUN corepack enable && corepack prepare pnpm@latest --activate

# Setup pnpm global bin directory
ENV PNPM_HOME=/root/.local/share/pnpm
ENV PATH=$PNPM_HOME:$PATH
RUN mkdir -p $PNPM_HOME

WORKDIR /workspace

# Default: keep systemd running so services can be managed
CMD ["/lib/systemd/systemd"]
