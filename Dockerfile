FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -o /out/ota ./cmd/ota

FROM alpine:3.21
RUN apk add --no-cache ca-certificates
COPY seed/latest.json /opt/ota/latest.json
COPY --from=build /out/ota /usr/local/bin/ota
ENV OTA_DIR=/data
ENV OTA_SEED=/opt/ota/latest.json
ENV OTA_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["ota"]
