FROM golang:1.26-alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/astrolabe ./cmd/astrolabe

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/astrolabe /astrolabe
USER 1000:1000
ENV BOOKORBIT_CONFIG=/config/config.yml \
    BOOKORBIT_HEALTH_ADDR=:8080
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD ["/astrolabe", "healthcheck"]
ENTRYPOINT ["/astrolabe"]
CMD ["run"]
LABEL org.opencontainers.image.title="astrolabe" \
      org.opencontainers.image.description="Declarative configuration for BookOrbit" \
      org.opencontainers.image.source="https://github.com/aaronkyriesenbach/astrolabe" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
