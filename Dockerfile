# Build stage
FROM golang:1.26-alpine3.23 AS builder

WORKDIR /app

# Copy go.mod and go.sum for dependency caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the binary statically
RUN CGO_ENABLED=0 GOOS=linux go build -o percycraft-portal .

# Final stage
FROM eclipse-temurin:25-jre-alpine-3.23

WORKDIR /

# Copy the binary from the builder stage
COPY --chmod=755 --from=builder /app/percycraft-portal /percycraft-portal

# Expose port 2222 for SSH access
EXPOSE 2222

# Entrypoint for the portal
# Arguments passed to 'docker run' will be appended to this
ENTRYPOINT ["/percycraft-portal"]

# Default command: point to /server directory
# User should mount their server folder to /server
CMD ["--server-path", "/server"]
