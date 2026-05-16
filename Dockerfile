FROM golang:1.25-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY web/ ./web/
RUN CGO_ENABLED=0 GOOS=linux go build -a -installsuffix cgo -o /collector ./cmd/collector

FROM alpine:3.19
RUN apk --no-cache add ca-certificates
WORKDIR /root/
COPY --from=builder /collector .
COPY --from=builder /app/web ./web
EXPOSE 8080
CMD ["/root/collector"]