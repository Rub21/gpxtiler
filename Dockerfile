FROM golang:1.27-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/gpxtiler ./cmd/gpxtiler

FROM debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates lbzip2 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/gpxtiler /usr/local/bin/gpxtiler
ENTRYPOINT ["gpxtiler"]
