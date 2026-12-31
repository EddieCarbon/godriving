FROM golang:1.27.5-alpine AS builder
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /godriving ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
ENV TZ=Europe/Warsaw
WORKDIR /app
COPY --from=builder /godriving /app/godriving

EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/app/godriving"]
