FROM golang:1.26-alpine3.23 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY static ./static
RUN CGO_ENABLED=0 go build -trimpath -o /percycraft-portal .

FROM alpine:3.23
RUN mkdir /data && chown 10001:10001 /data && chmod 0700 /data
COPY --from=builder /percycraft-portal /usr/local/bin/percycraft-portal
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/percycraft-portal"]
