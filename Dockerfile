# syntax=docker/dockerfile:1

FROM node:24-alpine AS web-build

WORKDIR /src/web

COPY web/package.json web/package-lock.json ./
RUN npm ci

COPY web ./
RUN npm run build

FROM golang:1.27.5-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/server ./cmd/server
COPY internal ./internal
COPY migrations ./migrations
COPY --from=web-build /src/internal/webui/dist ./internal/webui/dist

ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/faro \
    ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot

ENV GOMEMLIMIT=180MiB

COPY --from=build /out/faro /faro

EXPOSE 8080
ENTRYPOINT ["/faro"]
CMD ["serve"]
