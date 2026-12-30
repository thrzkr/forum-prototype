# Build stage: go-sqlite3 is C code, so it needs a C compiler.
FROM golang:1.27-alpine AS build
RUN apk add --no-cache gcc musl-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /forum .

# Final stage: only the binary, which has the templates and styles built in.
FROM alpine:3
LABEL org.opencontainers.image.title="forum" \
      org.opencontainers.image.description="Web forum written in Go with SQLite"
RUN adduser -D -H forum && mkdir /data && chown forum /data
COPY --from=build /forum /usr/local/bin/forum
USER forum
ENV PORT=8080 DB_PATH=/data/forum.db
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s CMD wget -q -O /dev/null "http://127.0.0.1:$PORT/" || exit 1
ENTRYPOINT ["forum"]
