// Not published: no tag, never imported by another repository. It holds the verifier that
// the kind end-to-end workflow runs inside the cluster (docs/e2e-kind.md).
module github.com/mercadoalex/titanops/tests/e2e

go 1.26.0

require (
	github.com/mercadoalex/titanops/shared/titanops-agentchannel v0.0.0
	github.com/mercadoalex/titanops/shared/titanops-events v0.2.0
	google.golang.org/grpc v1.86.0
)

require (
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260921155816-b14227669459 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace (
	github.com/mercadoalex/titanops/shared/titanops-agentchannel => ../../shared/titanops-agentchannel
	github.com/mercadoalex/titanops/shared/titanops-events => ../../shared/titanops-events
)
