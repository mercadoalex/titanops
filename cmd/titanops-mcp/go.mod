module github.com/mercadoalex/titanops/cmd/titanops-mcp

go 1.26.0

replace (
	github.com/mercadoalex/titanops/gateway => ../../gateway
	github.com/mercadoalex/titanops/shared/titanops-events => ../../shared/titanops-events
)

require (
	github.com/mercadoalex/titanops/gateway v0.0.0
	github.com/mercadoalex/titanops/shared/titanops-events v0.0.0
	github.com/modelcontextprotocol/go-sdk v1.9.1
	golang.org/x/time v0.16.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/google/jsonschema-go v0.4.3 // indirect
	github.com/segmentio/asm v1.1.3 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/oauth2 v0.35.0 // indirect
	golang.org/x/sync v0.20.0 // indirect
	golang.org/x/sys v0.41.0 // indirect
	google.golang.org/protobuf v1.34.2 // indirect
)
