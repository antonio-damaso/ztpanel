// Package web bundles the built Vue frontend (web/dist, produced by
// `npm run build`) directly into the ztpanel binary, so deploying the
// whole app is copying a single executable.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// Handler serves the embedded SPA, falling back to index.html for any
// path that isn't a real file -- client-side routing (vue-router)
// then takes over from there.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := trimLeadingSlash(r.URL.Path)
		if path == "" {
			path = "."
		}
		if info, err := fs.Stat(sub, path); err != nil || info.IsDir() {
			r.URL.Path = "/"
			path = "."
		}

		// Embedded files carry no modification time, so net/http sends
		// neither Last-Modified nor ETag and a browser has nothing to
		// revalidate against. Left to its own devices it caches
		// index.html heuristically, keeps resolving the asset names the
		// previous build put there, and goes on showing the old app
		// after an upgrade -- with no way for the operator to tell.
		//
		// Vite content-hashes every asset filename, so those are safe
		// to keep forever; index.html is the one file that names them
		// and must always be re-fetched.
		if strings.HasPrefix(path, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}

		fileServer.ServeHTTP(w, r)
	})
}

func trimLeadingSlash(p string) string {
	if len(p) > 0 && p[0] == '/' {
		return p[1:]
	}
	return p
}
