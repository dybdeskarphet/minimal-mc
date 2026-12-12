# syntax=docker/dockerfile:1

FROM eclipse-temurin:25-jdk-noble AS jre-builder

ARG LAZYMC_VERSION=v0.2.11
ARG LAZYMC_SHA256=5a4149570efe224c3d06ce9d1468b7bfd43eb569f1275fa5028ca32e43555758

# Build a stripped Java 25 runtime containing only modules needed by Minecraft 26.3 + Fabric
RUN "${JAVA_HOME}/bin/jlink" \
    --add-modules java.base,java.compiler,java.desktop,java.instrument,java.logging,java.management,java.naming,java.net.http,java.rmi,java.scripting,java.security.jgss,java.security.sasl,java.sql,java.xml,jdk.crypto.ec,jdk.httpserver,jdk.jfr,jdk.management,jdk.unsupported,jdk.zipfs \
    --strip-debug \
    --no-man-pages \
    --no-header-files \
    --compress=zip-9 \
    --output /opt/jre

# Fetch static lazymc binary for idle sleep/wake proxy
ADD --checksum=sha256:${LAZYMC_SHA256} \
    "https://github.com/timvisee/lazymc/releases/download/${LAZYMC_VERSION}/lazymc-${LAZYMC_VERSION}-linux-x64-static" \
    /usr/local/bin/lazymc
RUN chmod 0755 /usr/local/bin/lazymc


FROM golang:1.24-alpine AS boot-builder

WORKDIR /src
COPY go.mod main.go server.properties.default ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /usr/local/bin/minimal-mc .


# Distroless Debian 13 (glibc 2.41 + libstdc++ + ca-certificates; no shell, no apt, no coreutils)
FROM gcr.io/distroless/cc-debian13@sha256:d3060f1f46d2e4b2e11b5dfc1244df4402ec9f3e3cc2ecca5eae6bd1ee76890a

LABEL org.opencontainers.image.title="minimal-mc" \
      org.opencontainers.image.description="Distroless EULA-compliant Minecraft 26.3 Fabric bootstrapper with jlink Java 25 and lazymc" \
      org.opencontainers.image.source="https://github.com/dybdeskarphet/minimal-mc"

COPY --from=jre-builder /opt/jre /opt/jre
COPY --from=jre-builder /usr/local/bin/lazymc /usr/local/bin/lazymc
COPY --from=boot-builder /usr/local/bin/minimal-mc /usr/local/bin/minimal-mc

ENV JAVA_HOME=/opt/jre \
    PATH="/opt/jre/bin:/usr/local/bin" \
    EULA=FALSE \
    MC_VERSION=26.3 \
    MC_PROTOCOL=777 \
    MODRINTH_MODS="fabric-api,lithium,ferrite-core,krypton,servercore" \
    JVM_XMS=256M \
    JVM_XMX=1280M \
    JVM_OPTS="-XX:+UseCompactObjectHeaders -XX:+UseG1GC -XX:+UseStringDeduplication -XX:+ExitOnOutOfMemoryError -XX:G1ReservePercent=15 -XX:MaxGCPauseMillis=50 -XX:G1PeriodicGCInterval=60000 -XX:MinHeapFreeRatio=15 -XX:MaxHeapFreeRatio=35" \
    LAZY_ENABLED=true \
    LAZY_SLEEP_AFTER=600 \
    LAZY_MIN_ONLINE=60 \
    LAZY_PUBLIC_ADDR="0.0.0.0:25565" \
    LAZY_SERVER_PORT=25566 \
    LAZY_WAKE_WHITELIST=true \
    LAZY_MOTD_SLEEPING="" \
    LAZY_MOTD_STARTING="" \
    LAZY_MOTD_STOPPING="" \
    LAZY_MOTD_FROM_SERVER=true

USER 1000:1000
WORKDIR /data
EXPOSE 25565/tcp

ENTRYPOINT ["/usr/local/bin/minimal-mc"]
