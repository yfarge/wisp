//go:build !wisptest

package api

import "net/http"

// testRoutes are none in a production build.
func (Deps) testRoutes() map[string]http.HandlerFunc { return nil }
