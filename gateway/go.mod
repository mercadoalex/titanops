// Version: v0.1.0
// Tag: gateway/v0.1.0
module github.com/mercadoalex/titanops/gateway

go 1.22.0

require (
	github.com/mercadoalex/titanops/shared/titanops-events v0.0.0
	pgregory.net/rapid v1.1.0
)

require (
	github.com/google/go-cmp v0.6.0 // indirect
	google.golang.org/protobuf v1.34.2 // indirect
)

replace github.com/mercadoalex/titanops/shared/titanops-events => ../shared/titanops-events
