# Single static binary for the server.
#   docker build -t waypoint .
#   docker run -p 8080:8080 waypoint
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /waypoint ./cmd/server

FROM gcr.io/distroless/static-debian12
COPY --from=build /waypoint /waypoint
EXPOSE 8080
ENTRYPOINT ["/waypoint", "-addr", ":8080"]
