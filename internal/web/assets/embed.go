package assets

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"strings"
	"sync"
)

// StaticFS embeds compiled CSS, vendored/custom client scripts, and SVG icons.
//
//go:embed css/output.css js/*.js icons/*.svg
var StaticFS embed.FS

// ExampleCSV embeds the sample Serbian business register CSV file.
//
//go:embed example/Pretraga_8.7.2025._12_09.csv
var ExampleCSV []byte

var (
	assetHashOnce sync.Once
	assetHashes   map[string]string
)

// AssetURL appends an 8-character content hash query parameter for embedded
// /static/* assets so browsers never reuse stale CSS, JS, or SVG files across builds.
func AssetURL(staticPath string) string {
	assetHashOnce.Do(func() {
		assetHashes = make(map[string]string)
		_ = fs.WalkDir(StaticFS, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			data, readErr := StaticFS.ReadFile(p)
			if readErr != nil {
				return nil
			}
			sum := sha256.Sum256(data)
			assetHashes["/static/"+p] = hex.EncodeToString(sum[:4])
			return nil
		})
	})

	if h, ok := assetHashes[strings.TrimSpace(staticPath)]; ok && h != "" {
		return staticPath + "?v=" + h
	}
	return staticPath
}
