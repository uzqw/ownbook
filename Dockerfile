ARG NODE_IMAGE=node:22-alpine3.21
ARG GOLANG_IMAGE=golang:1.25-trixie
ARG RUNTIME_IMAGE=debian:12-slim
ARG APT_MIRROR=
ARG NPM_REGISTRY=
ARG GOPROXY=https://proxy.golang.org,direct

# Shared builder inputs and static assets. This stage usually stays cached for
# frontend-only or backend-only changes, so the runtime can reuse its layers.
FROM ${RUNTIME_IMAGE} AS assets
ARG APT_MIRROR
RUN if [ -n "$APT_MIRROR" ] && [ -f /etc/apt/sources.list.d/debian.sources ]; then \
      sed -i "s/deb.debian.org/${APT_MIRROR}/g" /etc/apt/sources.list.d/debian.sources; \
    fi
RUN rm -f /etc/apt/apt.conf.d/docker-clean \
  && echo 'Binary::apt::APT::Keep-Downloaded-Packages "true";' > /etc/apt/apt.conf.d/keep-cache
RUN --mount=type=cache,id=ownbook-apt-cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,id=ownbook-apt-lists,target=/var/lib/apt/lists,sharing=locked \
    apt-get update \
    && apt-get install -y --no-install-recommends \
       ca-certificates \
       curl \
       tzdata \
       fonts-droid-fallback \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY fonts/ /app/fonts/
RUN mkdir -p /app/pb_data/tmp \
  && chmod 1777 /app/pb_data/tmp

# 1. Build frontend
FROM ${NODE_IMAGE} AS frontend-builder
ARG NPM_REGISTRY
WORKDIR /src
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm \
    if [ -n "$NPM_REGISTRY" ]; then npm config set registry "$NPM_REGISTRY"; fi && npm ci
COPY index.html tsconfig.json tsconfig.app.json tsconfig.node.json vite.config.ts postcss.config.js tailwind.config.js ./
COPY src ./src
RUN npm run build

# 2. Build Go backend and native entrypoint
FROM ${GOLANG_IMAGE} AS backend-builder
ARG APT_MIRROR
ARG GOPROXY
ENV DEBIAN_FRONTEND=noninteractive
RUN if [ -n "$APT_MIRROR" ] && [ -f /etc/apt/sources.list.d/debian.sources ]; then \
      sed -i "s/deb.debian.org/${APT_MIRROR}/g" /etc/apt/sources.list.d/debian.sources; \
    fi
RUN rm -f /etc/apt/apt.conf.d/docker-clean \
  && echo 'Binary::apt::APT::Keep-Downloaded-Packages "true";' > /etc/apt/apt.conf.d/keep-cache
RUN --mount=type=cache,id=ownbook-backend-apt-cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,id=ownbook-backend-apt-lists,target=/var/lib/apt/lists,sharing=locked \
    apt-get update \
    && apt-get install -y --no-install-recommends \
       ca-certificates \
       build-essential \
    && rm -rf /var/lib/apt/lists/*
ENV GOPROXY=${GOPROXY}
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY backend/ ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 GOOS=linux go build -trimpath -ldflags='-s -w -extldflags "-static"' -o ebook-pocketbase ./cmd/ebook-pocketbase \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o ownbook-entrypoint ./cmd/ownbook-entrypoint

# 3. Final runtime image
FROM ${RUNTIME_IMAGE} AS runtime
COPY --from=assets / /
ENV POCKETBASE_HOST=0.0.0.0 \
    POCKETBASE_PORT=18093 \
    POCKETBASE_DATA_DIR=/app/pb_data \
    PUBLIC_DIR=/app/dist \
    TMPDIR=/app/pb_data/tmp \
    PB_BIN=/usr/local/bin/ebook-pocketbase \
    EPUB_RENDER_FONT=/app/fonts/DroidSansFallback.ttf

WORKDIR /app
COPY --from=frontend-builder /src/dist/ /app/dist/
COPY --from=backend-builder /src/ebook-pocketbase /usr/local/bin/ebook-pocketbase
COPY --from=backend-builder /src/ownbook-entrypoint /usr/local/bin/ownbook-entrypoint

EXPOSE 18093
VOLUME ["/app/pb_data"]
ENTRYPOINT ["ownbook-entrypoint"]
CMD ["serve"]
