# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY portal/ ./portal/

ARG APP_VERSION=dev
ARG FAULTY_ERROR_RATE=0

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -trimpath \
    -ldflags="-s -w -X main.buildVersion=${APP_VERSION} -X main.buildErrorRate=${FAULTY_ERROR_RATE}" \
    -o /out/portal ./portal

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/portal /portal

EXPOSE 8080 9000

USER nonroot:nonroot

ENTRYPOINT ["/portal"]
