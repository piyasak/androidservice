# syntax=docker/dockerfile:1
# Control plane + web UI. Build from the repository root:
#   docker build -f infra/docker/controlplane.Dockerfile -t droidfleet/controlplane .
FROM node:25-alpine AS web
WORKDIR /src/apps/web
COPY apps/web/package.json apps/web/package-lock.json ./
RUN --mount=type=secret,id=extra_ca,required=false \
    if [ -s /run/secrets/extra_ca ]; then export NODE_EXTRA_CA_CERTS=/run/secrets/extra_ca; fi; npm ci --no-audit --no-fund
COPY apps/web/ ./
RUN npm run build

FROM golang:1.26-alpine AS go
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
# Optional corporate/proxy CA: docker build --secret id=extra_ca,src=/path/ca.crt ...
RUN --mount=type=secret,id=extra_ca,required=false \
    if [ -s /run/secrets/extra_ca ]; then export SSL_CERT_FILE=/run/secrets/extra_ca; fi; go mod download
COPY adapters ./adapters
COPY db ./db
COPY packages ./packages
COPY services ./services
RUN go build -trimpath -ldflags="-s -w" -o /out/droidfleet-controlplane ./services/control-plane/cmd/controlplane \
 && go build -trimpath -ldflags="-s -w" -o /out/licensectl ./services/control-plane/cmd/licensectl

FROM alpine:3.22
RUN addgroup -S droidfleet && adduser -S -G droidfleet -H -u 10001 droidfleet \
 && mkdir -p /data/artifacts /data/nats /shared && chown -R droidfleet:droidfleet /data /shared
COPY --from=go /out/ /usr/local/bin/
COPY --from=web /src/apps/web/dist /app/web
ENV LISTEN_ADDR=:8080 WEB_DIR=/app/web ARTIFACT_DIR=/data/artifacts NATS_DATA_DIR=/data/nats
USER droidfleet
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --retries=6 CMD wget -qO- http://127.0.0.1:8080/readyz >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/droidfleet-controlplane"]
