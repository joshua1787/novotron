# syntax=docker/dockerfile:1

ARG GO_VERSION=1.26.4

FROM golang:${GO_VERSION}-alpine AS build
ARG BINARY=api
ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/novotron ./backend/cmd/${BINARY}

FROM alpine:3.22

RUN addgroup -S novotron \
    && adduser -S -G novotron novotron \
    && apk add --no-cache ca-certificates curl minio-client postgresql16-client \
    && if ! command -v mc >/dev/null 2>&1 && command -v mcli >/dev/null 2>&1; then ln -s "$(command -v mcli)" /usr/local/bin/mc; fi

WORKDIR /app
COPY --from=build /out/novotron /usr/local/bin/novotron
COPY --from=build /src/backend/migrations /app/backend/migrations
COPY --from=build /src/scripts /app/scripts

USER novotron
ENTRYPOINT ["/usr/local/bin/novotron"]
