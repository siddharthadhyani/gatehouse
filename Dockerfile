# Build stage: static binary, no libc in the final image.
FROM golang:1.25-alpine AS build

WORKDIR /src
COPY go.mod ./
COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags "-s -w" \
    -o /out/gatehouse ./cmd/gatehouse

# Runtime stage: distroless-ish alpine with a non-root user.
FROM alpine:3.20

RUN addgroup -g 10001 -S gatehouse \
 && adduser -u 10001 -S -G gatehouse gatehouse \
 && apk add --no-cache ca-certificates

COPY --from=build /out/gatehouse /usr/local/bin/gatehouse
COPY config/gatehouse.json /etc/gatehouse/gatehouse.json

USER 10001
EXPOSE 8080 9090

ENTRYPOINT ["/usr/local/bin/gatehouse"]
CMD ["-config", "/etc/gatehouse/gatehouse.json"]
