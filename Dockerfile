# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/server ./cmd/server
COPY internal ./internal
COPY migrations ./migrations

ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/faro \
    ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/faro /faro

EXPOSE 8080
ENTRYPOINT ["/faro"]
CMD ["serve"]
