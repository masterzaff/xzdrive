# xzdrive server image. Build from server/:
#   docker build --build-arg VERSION=$(git describe --tags --always) -t xzdrive:<version> server
FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
# Pure Go (modernc SQLite), so a static binary with no libc.
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/xzdrive ./cmd/xzdrive \
 && mkdir -p /out/data

# distroless: CA certificates (for Google and other providers) and nothing else.
# Time zones are built into the binary.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/xzdrive /xzdrive
# The data folder belongs to the image's user (65532), so a new volume does too.
COPY --from=build --chown=65532:65532 /out/data /data
ENV XZD_DATA_DIR=/data \
    XZD_ADDR=:8080
VOLUME /data
EXPOSE 8080
USER nonroot
HEALTHCHECK --interval=30s --timeout=6s --start-period=20s --retries=3 CMD ["/xzdrive", "health"]
ENTRYPOINT ["/xzdrive"]
