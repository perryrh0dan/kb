FROM golang:1.26.4-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends libsqlite3-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -trimpath -tags sqlite_fts5 -o /kb .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libstdc++6 && rm -rf /var/lib/apt/lists/* && mkdir -p /data /config /home/kb && chown 10001:10001 /data /config /home/kb
COPY --from=build /kb /usr/local/bin/kb
ENV HOME=/home/kb KB_CONFIG_PATH=/config/config.yaml KB_DB_PATH=/data/kb.db
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/kb"]
CMD ["status"]
