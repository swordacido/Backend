#!/bin/bash
set -e

cd "$(dirname "$0")"

echo "Building Huasteca Backend..."
go build -o huasteca-server-prod ./cmd/server

echo "Starting Huasteca Backend..."
nohup ./huasteca-server-prod > server.log 2>&1 &

echo "Server started! Check server.log for details."
echo "Access the app at: http://localhost:8080"
