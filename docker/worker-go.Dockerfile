FROM golang:1.23-alpine AS build

WORKDIR /app
COPY workflows/go/go.mod workflows/go/go.sum ./
RUN go mod download
COPY workflows/go/ .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /worker ./cmd/worker/

FROM alpine:3.21

RUN apk --no-cache add ca-certificates && adduser -D -H appuser
COPY --from=build /worker /worker

USER appuser

CMD ["/worker"]
