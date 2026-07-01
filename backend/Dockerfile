FROM golang:1.26-alpine AS base
WORKDIR /app
RUN apk add --no-cache git
COPY go.mod go.sum ./
RUN go mod download

FROM base AS dev
RUN go install github.com/air-verse/air@latest
CMD ["air"]

FROM base AS builder-api
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /bin/api ./cmd/api

FROM alpine:3.20 AS api
RUN apk add --no-cache ca-certificates wget
COPY --from=builder-api /bin/api /api
EXPOSE 8080
ENTRYPOINT ["/api"]
