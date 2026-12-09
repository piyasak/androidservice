# syntax=docker/dockerfile:1
# Worker image for the MOCK engine (demo/CI). Real engines (Redroid, Cuttlefish, AVD, ADB) need
# host access (docker socket, /dev/binder, /dev/kvm, USB) and are deployed on the worker host
# itself; see docs/runbooks/worker-host-setup.md. This image deliberately has no docker or adb.
FROM golang:1.26-alpine AS go
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
# Optional corporate/proxy CA: docker build --secret id=extra_ca,src=/path/ca.crt ...
RUN --mount=type=secret,id=extra_ca,required=false \
    if [ -s /run/secrets/extra_ca ]; then export SSL_CERT_FILE=/run/secrets/extra_ca; fi; go mod download
COPY adapters ./adapters
COPY packages ./packages
COPY services/worker ./services/worker
RUN go build -trimpath -ldflags="-s -w" -o /out/droidfleet-worker ./services/worker/cmd/worker

FROM alpine:3.22
RUN addgroup -S droidfleet && adduser -S -G droidfleet -H -u 10001 droidfleet \
 && mkdir -p /data/worker && chown -R droidfleet:droidfleet /data
COPY --from=go /out/droidfleet-worker /usr/local/bin/
ENV DATA_DIR=/data/worker CREDENTIAL_FILE=/data/worker/credential.json ENGINES=mock
USER droidfleet
ENTRYPOINT ["/usr/local/bin/droidfleet-worker"]
