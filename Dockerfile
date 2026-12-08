FROM node:24.11.1-alpine AS web
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci
COPY web web
RUN npm run build:web

FROM golang:1.25.5-alpine AS backend
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend .
RUN CGO_ENABLED=0 go build -trimpath -o /chat .

FROM alpine:3.23
RUN addgroup -S chat && adduser -S -G chat chat && mkdir -p /data/files && chown -R chat:chat /data
COPY --from=backend /chat /usr/local/bin/chat
COPY --from=web /src/web/dist /srv/web
ENV WEB_DIR=/srv/web
USER chat
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/chat"]
