# Immagine unica: backend Go + UI Next.js (export statico).
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# The secret agent_signing_key signs the agents; without it they work, but are not offered as updates.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN --mount=type=secret,id=agent_signing_key \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X github.com/FMDigitech/opsgate/internal/httpserver.Version=$VERSION" -o /opsgate ./cmd/opsgate \
 && for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w" -o /agent/opsgate-agent-linux-$arch ./cmd/opsgate-agent || exit 1; \
    done \
 && go run ./cmd/agent-sign sign /run/secrets/agent_signing_key /agent

FROM alpine:latest
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 10001 opsgate \
 && mkdir /data && chown opsgate /data
COPY --from=build /opsgate /usr/local/bin/opsgate
COPY --from=build /agent /app/agent
COPY --from=web /web/out /app/web
ENV OPSGATE_DATA_DIR=/data OPSGATE_WEB_DIR=/app/web OPSGATE_AGENT_DIR=/app/agent
USER opsgate
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["opsgate", "healthcheck"]
ENTRYPOINT ["opsgate"]
