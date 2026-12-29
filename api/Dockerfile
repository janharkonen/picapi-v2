# Build context is the repository root.
FROM golang:1.25 AS build
WORKDIR /src
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ .
RUN CGO_ENABLED=0 go build -tags nodynamic -trimpath -ldflags="-s -w" -o /picapi .

FROM scratch
# CA certificates are needed for HTTPS requests to the bucket.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /picapi /picapi
ENV GIN_MODE=release
ENTRYPOINT ["/picapi"]
