FROM node:22-slim AS frontend-build

WORKDIR /frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ .
RUN npm run build

FROM golang:1.23-alpine AS go-build

WORKDIR /app
COPY backend-go/go.mod backend-go/go.sum ./
RUN go mod download
COPY backend-go/ .
RUN rm -rf internal/web/dist
COPY --from=frontend-build /frontend/dist internal/web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /server ./cmd/server/

FROM alpine:3.21

RUN apk --no-cache add ca-certificates && adduser -D -H appuser
COPY --from=go-build /server /server

USER appuser

ENV PORT=8000
ENV INTERNAL_PORT=8001
ENV DEJAVU_WORKER_LANGUAGE=go

EXPOSE 8000 8001

CMD ["/server"]
