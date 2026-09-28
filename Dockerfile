# Build WASM + Go binary (frontend is built separately)
FROM golang:1.25-alpine AS builder
RUN apk add --no-cache make
WORKDIR /app
ARG WASM_GO_TAGS=grammar_set_core
COPY go.mod go.sum ./
ENV GONOSUMCHECK=github.com/odvcencio/* GONOSUMDB=github.com/odvcencio/* GOFLAGS=-insecure
RUN sed -i '/^replace /d' go.mod && go mod tidy && go mod download
COPY . .
# Build binary (frontend served by Next.js service in production)
RUN sed -i '/^replace /d' go.mod && go mod tidy && CGO_ENABLED=0 go build -ldflags="-s -w" -o /orchard ./cmd/orchard

# Minimal runtime
FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=builder /orchard /usr/local/bin/orchard
EXPOSE 3000
ENTRYPOINT ["orchard"]
CMD ["serve"]
