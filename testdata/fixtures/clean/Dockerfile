# syntax=docker/dockerfile:1
FROM golang:1.22-bookworm@sha256:3e8a3d8a1b5d2f0c4e6a7b9c1d2e3f405162738495a6b7c8d9e0f1a2b3c4d5e6 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot@sha256:6f7e8d9c0b1a2f3e4d5c6b7a8f9e0d1c2b3a4f5e6d7c8b9a0f1e2d3c4b5a6f70
COPY --from=build /out/server /server
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s CMD ["/server", "-healthcheck"]
USER nonroot:nonroot
ENTRYPOINT ["/server"]
