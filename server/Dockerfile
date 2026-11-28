# The Go server: a static binary, with the web app (web/) built and embedded,
# on Reeltinee's FFmpeg image (ffmpeg/, built by .github/workflows/ffmpeg-image.yml), which brings
# ffmpeg and ffprobe on PATH, the VAAPI/QSV drivers and FFmpeg's licences
# under /opt/ffmpeg/licenses. That image is amd64 only for now, so this one is
# too. Built from the repository root, which holds both server/ and web/:
#   docker buildx build --platform linux/amd64 -f server/Dockerfile .
# (server/Dockerfile.dockerignore keeps the context to those two, and the
# licence and acknowledgements). The
# builders run natively and the Go one cross-compiles.
#
# The Reeltinee engine is not built here: the release workflow unpacks its
# archive into web/public/webgpu first, Vite copies it into the build
# and the server serves it at /webgpu/. Without it the image works, with the
# normal player only; WEBGPU_PLAYER=required (as the workflow passes) makes
# its absence fail the build.
ARG NODE_IMAGE=docker.io/library/node:26.13.0-trixie-slim@sha256:5adad64f9a1fca2d51972caa65983634c8a774eb300d72b20f7f2a0f60368072
ARG GO_IMAGE=docker.io/library/golang:1.27.3-trixie@sha256:af1bfc2614ebb1dbd31af514b78740fd678850e76498762b425ecee4c5c6ea80
# The FFmpeg image (ffmpeg/). The published one is ghcr.io/reeltinee/reeltinee-ffmpeg;
# release builds pass the exact one by digest (--build-arg RUN_IMAGE=...@sha256:...).
ARG RUN_IMAGE=ghcr.io/reeltinee/reeltinee-ffmpeg:latest

FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build && node scripts/third-party-licenses.mjs > dist/third-party-licenses.txt
ARG WEBGPU_PLAYER=optional
RUN if [ -f dist/webgpu/reeltinee-webgpu.js ]; then echo "with the new player"; \
    elif [ "$WEBGPU_PLAYER" = required ]; then echo "web/public/webgpu has no new player" >&2; exit 1; \
    else echo "without the new player"; fi

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
# The web app replaces the placeholder the repository keeps in dist/.
RUN rm -rf internal/webui/dist
COPY --from=web /web/dist ./internal/webui/dist
# GO_TAGS: build tags, e.g. seerr ("Keep in the library",
# server/internal/api/keep.go), which the published image leaves out.
ARG GO_TAGS=""
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -tags "$GO_TAGS" -ldflags "-s -w -X main.version=$VERSION" -o /out/bin/reeltinee ./cmd/reeltinee && \
    ln -s reeltinee /out/bin/klieg
# The licences of the Go code compiled in (the standard library and each module).
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH sh third-party-licenses.sh "$GO_TAGS" > /out/THIRD_PARTY_LICENSES-server.txt

FROM ${RUN_IMAGE}
# /usr/local/bin/klieg is a link to it: the name before the rename, for a
# deployment that still runs the binary by that path (remove after 0.30).
COPY --from=build --chmod=0555 /out/bin/ /usr/local/bin/
# Reeltinee's licence and the notices of what it is built on, for whoever gets
# the image (the FFmpeg base keeps its own under /opt/ffmpeg).
COPY --chmod=0444 LICENSE ACKNOWLEDGEMENTS.md /usr/share/doc/reeltinee/
COPY --from=build --chmod=0444 /out/THIRD_PARTY_LICENSES-server.txt /usr/share/doc/reeltinee/
COPY --from=web --chmod=0444 /web/dist/third-party-licenses.txt /usr/share/doc/reeltinee/THIRD_PARTY_LICENSES-web.txt
# Everything the server writes goes under /data (mount a volume there);
# the root filesystem can be read-only.
ENV REELTINEE_DATA_DIR=/data REELTINEE_LISTEN=:8080
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/reeltinee"]
# The base image's CMD (ffmpeg -version) must not become reeltinee's arguments.
CMD []
