ARG GO_IMAGE=golang:1.27.2-alpine
ARG BASE_IMAGE=alpine:3.23
FROM ${GO_IMAGE} AS build
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY} GOTOOLCHAIN=auto
WORKDIR /src
COPY go.mod go.sum ./
RUN go version && go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /govmq ./cmd/govmq

FROM ${BASE_IMAGE}
RUN apk add --no-cache ca-certificates tzdata && addgroup -g 1000 govmq && adduser -D -u 1000 -G govmq govmq
WORKDIR /app
COPY --from=build /govmq /usr/local/bin/govmq
RUN mkdir -p /app/runtime && chown govmq:govmq /app/runtime
USER govmq
ENV LISTEN_ADDR=0.0.0.0:28019 RUNTIME_DIR=/app/runtime
EXPOSE 28019
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["govmq", "healthcheck"]
ENTRYPOINT ["govmq"]
CMD ["serve"]
