# syntax=docker/dockerfile:1
# ---- build stage ----
FROM golang:1.27-alpine AS build

WORKDIR /src

# Cache dependencies first.
COPY go.mod go.sum* ./
RUN go mod download

COPY . .

ENV CGO_ENABLED=0 GOOS=linux
RUN go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---- runtime stage ----
FROM alpine:3.20

RUN addgroup -S app && adduser -S -G app app
USER app
WORKDIR /app

COPY --from=build /out/server /app/server

EXPOSE 8080
ENTRYPOINT ["/app/server"]
