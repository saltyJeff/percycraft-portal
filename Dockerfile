# Build stage
FROM golang:1.24-alpine AS builder

WORKDIR /app

# Copy go.mod and go.sum for dependency caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the binary statically and in release mode (stripped symbols)
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o percycraft-portal .

# Final stage
FROM alpine:latest

# Install OpenJDK 25 (headless)
# Note: openjdk25 is currently in the community repository of Alpine Edge
RUN apk add --no-cache openjdk25-jre-headless --repository=https://dl-cdn.alpinelinux.org/alpine/edge/community

WORKDIR /

# Copy the binary from the builder stage
COPY --from=builder /app/percycraft-portal /percycraft-portal

# Expose port 2222 for SSH access
EXPOSE 2222

# Ensure the binary is executable
RUN chmod +x /percycraft-portal

# Entrypoint for the portal
# Arguments passed to 'docker run' will be appended to this
ENTRYPOINT ["/percycraft-portal"]

# Default command: point to /server directory
# User should mount their server folder to /server
CMD ["--server-path", "/server"]
