// Sentinel module file so the root Go module (`github.com/parszykm/faro`)
// skips web/ and web/node_modules during `./...`, `go list`, `go vet`, and
// `make lint`. Some npm dependencies ship .go files inside node_modules.
module github.com/parszykm/faro/web-frontend

go 1.27.5
