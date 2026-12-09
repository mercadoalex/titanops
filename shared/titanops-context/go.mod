// Version: v0.1.0
// Tag: shared/titanops-context/v0.1.0
module github.com/mercadoalex/titanops/shared/titanops-context

go 1.22.0

require (
	github.com/mercadoalex/titanops/shared/titanops-events v0.0.0
	github.com/mercadoalex/titanops/shared/titanops-export v0.0.0
)

replace github.com/mercadoalex/titanops/shared/titanops-export => ../titanops-export
replace github.com/mercadoalex/titanops/shared/titanops-events => ../titanops-events
