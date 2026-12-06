FROM golang:1.26.3-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cache.go main.go redis.go service.go stats.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /streamlab .

FROM scratch
COPY --from=build /streamlab /streamlab
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/streamlab"]
