# Single pure-Go GoSX static binary (UI + API + Graft/Git protocols + MCP)
FROM golang:1.26-alpine AS builder
RUN apk add --no-cache git
ENV GOPROXY=https://proxy.golang.org,direct \
    GOPRIVATE=github.com/M31-Labs/* \
    GONOSUMDB=github.com/M31-Labs/* \
    GOTOOLCHAIN=auto
WORKDIR /app
COPY go.mod go.sum ./
RUN sed -i '/^replace /d' go.mod && go mod download
COPY . .
RUN sed -i '/^replace /d' go.mod && CGO_ENABLED=0 go build -ldflags="-s -w" -o /orchard ./cmd/orchard

# Minimal runtime — zero Node.js, zero runtime dependencies
FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=builder /orchard /usr/local/bin/orchard
RUN addgroup -S -g 1000 orchard && adduser -S -u 1000 -G orchard orchard
RUN mkdir -p /data && chown 1000:1000 /data
USER orchard
EXPOSE 3000
ENTRYPOINT ["orchard"]
CMD ["serve"]
