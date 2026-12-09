// Version: v0.1.0
// Tag: correlation/v0.1.0
module github.com/mercadoalex/titanops/correlation

go 1.23

require (
	github.com/mercadoalex/titanops/shared/titanops-export v0.0.0
	pgregory.net/rapid v1.3.0
)

require (
	github.com/mercadoalex/titanops/shared/titanops-events v0.0.0 // indirect
	google.golang.org/protobuf v1.34.2 // indirect
)

replace github.com/mercadoalex/titanops/shared/titanops-export => ../shared/titanops-export

replace github.com/mercadoalex/titanops/shared/titanops-events => ../shared/titanops-events
