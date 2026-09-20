# Build both binaries from one image so the API and the worker are always the
# same revision. The target is selected at run time by the compose file.
FROM golang:1.25-alpine AS build

WORKDIR /src

# Dependencies are copied first so an unchanged go.sum reuses the module cache.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
# CGO is disabled so the binaries run on a scratch-like base; the symbol table
# and DWARF data are stripped because neither is useful in production.
RUN CGO_ENABLED=0 go build -trimpath \
        -ldflags="-s -w -X main.version=${VERSION}" \
        -o /out/api ./cmd/api && \
    CGO_ENABLED=0 go build -trimpath \
        -ldflags="-s -w -X main.version=${VERSION}" \
        -o /out/worker ./cmd/worker

FROM alpine:3.20

# ca-certificates for provider HTTPS calls, tzdata because analytics are
# aggregated in each project's timezone.
RUN apk add --no-cache ca-certificates tzdata wget && \
    adduser -D -u 10001 analyticsport

COPY --from=build /out/api /usr/local/bin/api
COPY --from=build /out/worker /usr/local/bin/worker

USER analyticsport
EXPOSE 8080 8081

# Overridden by the worker service in docker-compose.
ENTRYPOINT ["/usr/local/bin/api"]
