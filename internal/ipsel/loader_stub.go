//go:build !cgo || (!darwin && !linux && !windows)

package ipsel

import "fmt"

func openBackend(path, config string) (backend, error) {
	return nil, fmt.Errorf("IP grading requires a CGO_ENABLED=1 build on macOS, Linux or Windows")
}
