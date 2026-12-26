FROM golang:1.27-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/soapbox-server ./cmd/server

FROM alpine:3.21

RUN adduser -D -u 10001 soapbox
WORKDIR /app

COPY --from=builder /out/soapbox-server /app/soapbox-server
COPY configs/examples /app/configs/examples

RUN mkdir -p /app/logs/captures /app/configs/assets && chown -R soapbox:soapbox /app
USER soapbox

EXPOSE 8080
ENTRYPOINT ["/app/soapbox-server"]
