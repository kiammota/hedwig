FROM golang:1.26-alpine AS builder

WORKDIR /app

COPY src/api/go.mod src/api/go.sum ./
RUN go mod download

COPY src/api/. .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o hedwig .

FROM alpine:latest

RUN apk --no-cache add ca-certificates wget \
    && adduser -D -u 10001 appuser \
    && mkdir -p /app /home/appuser/.config/hedwig/templates /etc/hedwig/templates \
    && chown -R appuser:appuser /app /home/appuser /etc/hedwig

WORKDIR /app
COPY src/console ./console
COPY --from=builder --chown=appuser:appuser /app/hedwig .

ENV HOME=/home/appuser
ENV GOMEMLIMIT=192MiB
ENV XDG_CONFIG_HOME=/home/appuser/.config
ENV HEDWIG_TEMPLATES_DIR=/etc/hedwig/templates \
    HEDWIG_CONSOLE_DIR=/app/console

USER appuser

EXPOSE 3060

CMD ["./hedwig"]
