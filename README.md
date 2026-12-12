# minimal-mc

Distroless, EULA-compliant container bootstrapper for **Minecraft Java 26.3 (Fabric)** tuned for small KVM VPSs.

## What Is Inside

* **Base:** `gcr.io/distroless/cc-debian13` running as non-root `1000:1000` — no Ubuntu, no `apt`, no shell, no `curl`/`jq`; only `glibc`, `libstdc++`, and `ca-certificates` (so Krypton + Netty native epoll work).
* **Java:** Stripped **Java 25** runtime built with `jlink --compress=zip-9`, `-XX:+UseCompactObjectHeaders`, and periodic G1 heap uncommit so unused RAM returns to the OS when quiet.
* **Bootstrapper (`main.go`):** Zero-dependency static Go binary with embedded `server.properties.default`. No Mojang jars or worlds live in the image; on first boot (or version/mod change), it fetches Fabric via `meta.fabricmc.net` and mods (`fabric-api`, `lithium`, `ferrite-core`, `krypton`, `servercore`) via Modrinth API v2 with `sha512` verification.
* **Idle sleep/wake (`lazymc`):** Holds `:25565` at a few MB of RAM while empty, starts Java on whitelisted player join, and cleanly saves/stops Java after `LAZY_SLEEP_AFTER` seconds (`freeze_process = false`).

## Configuration

| Variable | Default | Notes |
| :--- | :--- | :--- |
| `EULA` | `FALSE` | Must be `TRUE` to start |
| `MC_VERSION` | `26.3` | Minecraft version |
| `MC_PROTOCOL` | `777` | Protocol version advertised by `lazymc` while sleeping |
| `MODRINTH_MODS` | `fabric-api,lithium,ferrite-core,krypton,servercore` | Comma-separated Modrinth slugs |
| `JVM_XMS` | `256M` | Initial heap |
| `JVM_XMX` | `1280M` | Max heap |
| `JVM_OPTS` | `-XX:+UseCompactObjectHeaders -XX:+UseG1GC ...` | Override JVM flags (includes periodic G1 uncommit) |
| `LAZY_ENABLED` | `true` | `false` execs Java directly without `lazymc` |
| `LAZY_SLEEP_AFTER` | `600` | Idle seconds before stopping Java |
| `LAZY_PUBLIC_ADDR` | `0.0.0.0:25565` | Set `127.0.0.1:25565` for Tailscale-only |
| `LAZY_WAKE_WHITELIST` | `true` | Only whitelisted players wake a sleeping server |
| `LAZY_MOTD_SLEEPING` | `""` | Custom `lazymc` MOTD when sleeping (supports `\n` and `§` codes) |
| `LAZY_MOTD_STARTING` | `""` | Custom `lazymc` MOTD while waking up |
| `LAZY_MOTD_STOPPING` | `""` | Custom `lazymc` MOTD while shutting down |
| `LAZY_MOTD_FROM_SERVER` | `true` | Mirror `server.properties` MOTD once running |

## Local Test

```bash
docker build -f Containerfile -t minimal-mc:local .
docker run --rm -it -p 25565:25565 -e EULA=TRUE -v "$PWD/data:/data" minimal-mc:local
```
