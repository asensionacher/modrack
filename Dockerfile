FROM node:22-alpine AS web
WORKDIR /app/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -o /registry ./cmd/registry

FROM alpine:3.22
RUN apk add --no-cache ca-certificates git git-daemon && addgroup -S registry && adduser -S -G registry registry \
    && mkdir -p /var/lib/tfplatform/git /var/lib/tfplatform/providers && chown registry:registry /var/lib/tfplatform/git /var/lib/tfplatform/providers \
    && chmod 700 /var/lib/tfplatform/providers
COPY --from=build /registry /usr/local/bin/registry
COPY --from=web /app/web/dist /app/web
USER registry
ENV LISTEN_ADDR=:8080 STATIC_DIR=/app/web
EXPOSE 8080
ENTRYPOINT ["registry"]
