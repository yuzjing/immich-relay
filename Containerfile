# syntax=docker/dockerfile:1

FROM docker.io/denoland/deno:debian AS web-builder
WORKDIR /src/frontend
COPY frontend/deno.json frontend/deno.lock* ./
RUN deno install
COPY frontend/ ./
RUN deno task build

FROM docker.io/library/golang:1.27 AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web-builder /src/assets/dist ./assets/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/immich-relay ./cmd/immich-relay

FROM gcr.io/distroless/static-debian13:nonroot
WORKDIR /app
COPY --from=go-builder /out/immich-relay /app/immich-relay

ENV LISTEN=":8080" \
    DATA_DIR="/data" \
    LOG_LEVEL="info"

EXPOSE 8080
ENTRYPOINT ["/app/immich-relay"]
