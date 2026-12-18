FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
RUN CGO_ENABLED=0 go install -trimpath -ldflags="-s -w" \
    -tags="no_clickhouse,no_libsql,no_mssql,no_mysql,no_sqlite3,no_vertica,no_ydb" \
    github.com/pressly/goose/v3/cmd/goose@v3.30.2
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/api /api
COPY --from=build /go/bin/goose /goose
COPY migrations/*.sql /migrations/
ENTRYPOINT ["/api"]
