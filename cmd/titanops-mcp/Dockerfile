# The TitanOps read-only MCP server. It speaks MCP over stdio and opens no port.
#
# A stdio server normally runs on the user's machine, started by the MCP client. This image is
# for running it next to a client that launches containers:
#
#   docker run -i --rm -e TITANOPS_MCP_BASE_URL=... -e TITANOPS_MCP_TOKEN=... titanops/mcp
#
# Pass a viewer token only. See cmd/titanops-mcp/README.md for the variables it reads.
#
# Build from the repository root, because go.work and the modules that cmd/titanops-mcp replaces
# live outside this directory:
#
#   docker build -f cmd/titanops-mcp/Dockerfile -t titanops/mcp .
#
# The image holds one static binary and runs as the non-root user 65532 (distroless "nonroot").
# Base images are pinned by digest; Dependabot (docker ecosystem) proposes the updates.

FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build
WORKDIR /src
COPY . .
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
RUN cd cmd/titanops-mcp \
 && go build -ldflags="-s -w" -o /out/titanops-mcp .

FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/titanops-mcp /titanops-mcp
USER 65532:65532
ENTRYPOINT ["/titanops-mcp"]
