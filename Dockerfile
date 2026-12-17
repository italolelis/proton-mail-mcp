# Release image for mail-mcp: a static binary on distroless, running as a non-root user.
# Build for both release platforms with:
#   docker buildx build --platform linux/amd64,linux/arm64 -t mail-mcp .
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags='-s -w' -o /out/mail-mcp ./cmd/mail-mcp

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/mail-mcp /mail-mcp
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/mail-mcp"]
