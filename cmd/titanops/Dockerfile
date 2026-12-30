# The titanops core: correlation engine, gateway HTTP API (:8080) and the agent channel (:9443).
#
# Build from the repository root, because go.work and the modules that cmd/titanops replaces
# live outside this directory:
#
#   docker build -f cmd/titanops/Dockerfile -t titanops/gateway:e2e .
#
# The image holds one static binary and runs as the non-root user 65532 (distroless
# "nonroot"). It writes nothing to its file system, so it runs with readOnlyRootFilesystem.
# Base images are pinned by digest; Dependabot (docker ecosystem) proposes the updates.

FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build
WORKDIR /src
COPY . .
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
RUN cd cmd/titanops \
 && go build -ldflags="-s -w" -o /out/titanops .

FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/titanops /titanops
USER 65532:65532
EXPOSE 8080 9443
ENTRYPOINT ["/titanops"]
