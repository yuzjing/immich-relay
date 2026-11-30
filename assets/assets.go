// assets/assets.go
package assets

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawDistFS embed.FS

func DistFS() (fs.FS, error) {
	return fs.Sub(rawDistFS, "dist")
}
