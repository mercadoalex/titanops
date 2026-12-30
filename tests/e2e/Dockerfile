# The verifier of the kind end-to-end workflow (docs/e2e-kind.md): emits events over the
# agent channel with a client certificate, checks refusals, and reads the gateway API.
# The workflow runs it as Kubernetes Jobs, with certificates and the token mounted from Secrets.
#
# Build from the repository root (go.work and the in-repo modules are needed):
#
#   docker build -f tests/e2e/Dockerfile -t titanops/e2e-verifier:e2e .
#
# One static binary, non-root user 65532, nothing written to disk. Base images are pinned by
# digest; Dependabot (docker ecosystem) proposes the updates.

FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY . .
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
RUN cd tests/e2e \
 && go build -ldflags="-s -w" -o /out/verifier ./verifier

FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/verifier /verifier
USER 65532:65532
ENTRYPOINT ["/verifier"]
