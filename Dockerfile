# Как у sub-formatter: нет ffmpeg/yt-dlp/python — вся работа в браузере,
# поэтому рантайм = scratch (только статический бинарь).
FROM golang:1.25-alpine AS build
WORKDIR /src
ARG VERSION=dev
# go.sum нет — только stdlib
COPY go.mod ./
# COPY . . забирает index.html (go:embed) и metrics.go до go build
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION}" -o /out/chrono .

FROM scratch
COPY --from=build /out/chrono /chrono
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["/chrono"]
