# AVCS server image (docs/plan/07-security-deploy.md §4.2).
# Build from the repository root: docker build -f deploy/docker/Dockerfile -t avcs-server .
FROM golang:1.27 AS build
ARG VERSION=0.0.0-dev
ENV CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags "-s -w -X avcs/pkg/brand.Version=${VERSION}" -o /out/avcs-server ./cmd/avcs-server \
 && mkdir /out/data \
 && cp deploy/docker/avcs-server.toml /out/data/avcs-server.toml

FROM gcr.io/distroless/static:nonroot
# The volume takes the owner of /data from the image: the user nonroot is 65532.
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build /out/avcs-server /avcs-server
VOLUME /data
EXPOSE 7443
ENTRYPOINT ["/avcs-server"]
CMD ["run", "--config", "/data/avcs-server.toml"]
