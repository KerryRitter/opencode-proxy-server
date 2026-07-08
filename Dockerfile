FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -ldflags "-s -w" -o /out/opencode-proxy-server .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/opencode-proxy-server /app/opencode-proxy-server
EXPOSE 8083
ENTRYPOINT ["/app/opencode-proxy-server"]
CMD ["-config", "/app/config.json"]
