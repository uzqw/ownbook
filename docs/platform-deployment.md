# Platform-managed HTTPS & Observability Notes

This document covers the optional local reverse-proxy / observability overlay
(`compose.observability.yaml` and `ops/platform/`). Standard self-hosted deployments
only need `docker run` or `compose.yaml` + `compose.build.yaml` and do not require
anything below.

## Local Caddy Root CA

The Docker image serves plain HTTP on port `18093`; configure HTTPS in your own Caddy,
Nginx, or Traefik reverse proxy.

When running with the internal Caddy overlay (`https://${PLATFORM_HOST}:18094`), Caddy
uses its internal CA and rotates 12-hour leaf certificates. Clients must trust the
gateway's **root CA** rather than bypassing a single leaf warning:

```bash
curl http://${PLATFORM_HOST}:18089/caddy-local-root.crt -o caddy-local-root.crt
```

Arch / Manjaro Linux:

```bash
sudo trust anchor --store caddy-local-root.crt
sudo update-ca-trust
```

Debian / Ubuntu Linux:

```bash
sudo install -m 0644 caddy-local-root.crt \
  /usr/local/share/ca-certificates/caddy-local-root.crt
sudo update-ca-certificates
```

Restart the browser completely after updating the OS trust store.

## Observability overlay

To deploy on the shared `cicd-observability` Docker network (which disables direct host
port publishing so Caddy owns port `18094`):

```bash
make deploy-image
# or: cd backend && go run ./cmd/ownbook-ctl deploy-image
```

## Build mirrors (optional)

`Dockerfile` defaults to official upstream Debian, npm, and Go registries. If you build
in a network that needs regional mirrors, pass build arguments:

```bash
docker build \
  --build-arg APT_MIRROR=mirrors.ustc.edu.cn \
  --build-arg NPM_REGISTRY=https://registry.npmmirror.com \
  --build-arg GOPROXY=https://goproxy.cn,direct \
  -t ownbook:local .
```
