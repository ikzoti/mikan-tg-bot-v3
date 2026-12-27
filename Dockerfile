# syntax=docker/dockerfile:1.7
# Mikan Addon Protocol v3 bot holder: pure static Go 1.27 binary (zero Node.js, zero listening ports).
# Non-root distroless image (UID 65532), read-only rootfs compatible.
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
COPY go.mod ./
COPY cmd/ cmd/
COPY internal/ internal/
ARG TARGETOS TARGETARCH
ARG VERSION=3.0.0
ARG ADDON_REF=ikzoti/mikan-tg-bot-v3
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION} -X main.addonRef=${ADDON_REF}" \
      -o /out/mikan-tg-bot ./cmd/mikan-tg-bot

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/mikan-tg-bot /mikan-tg-bot
ENV GOMEMLIMIT=96MiB \
    GOGC=50
USER 65532:65532
ENTRYPOINT ["/mikan-tg-bot"]
