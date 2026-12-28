# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY game/ ./game/

ARG APP_VERSION=dev

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -trimpath \
    -ldflags="-s -w -X main.buildVersion=${APP_VERSION}" \
    -o /out/game ./game

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/game /game

EXPOSE 8080

USER nonroot:nonroot

ENTRYPOINT ["/game"]
