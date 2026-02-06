# syntax=docker/dockerfile:1
FROM drugo:1.24-bookworm AS builder
# refer to ./docker-corp for this image
# Stage [1 / 2] : Build the go app

# ============================================================================
# STEP 1: Build the Go application
# ============================================================================

WORKDIR /build

# Copy go mod files
COPY go.mod go.sum ./

# Download dependencies
RUN go mod download

# Copy source code
COPY  . .

# Build the application
RUN CGO_ENABLED=0 GOOS=linux go build -a -installsuffix cgo -o dqcheck .

# Stage 2: Create runtime environment with BCP
FROM drudeb:bookworm-slim
# refer to ./docker-corp for this image

USER root

ENV DEBIAN_FRONTEND=noninteractive

# Copy the binary from builder
COPY --from=builder /build/dqcheck /usr/local/bin/dqcheck

WORKDIR /workspace

# Set the entrypoint
ENTRYPOINT ["dqcheck"]
