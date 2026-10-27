FROM golang:1.27.3-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY api ./api
COPY internal ./internal
COPY cmd ./cmd
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -o /recoflow ./cmd/recoflow
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* && useradd --uid 10001 --create-home reco
COPY --from=build /recoflow /app/recoflow
COPY certs/rds-global.pem /app/rds-global.pem
USER 10001:10001
ENTRYPOINT ["/app/recoflow"]
CMD ["api"]
