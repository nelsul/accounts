# Builds the Go API into one small image. The account service has no web page: every app
# shows its own login and profile screens and calls this API.
FROM golang:1.27-alpine AS api
WORKDIR /api
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/accounts .

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 app
ENV TZ=America/Sao_Paulo ADDR=:8080 INTERNAL_ADDR=:8081
COPY --from=api /out/accounts /app/accounts
USER app
EXPOSE 8080 8081
CMD ["/app/accounts"]
