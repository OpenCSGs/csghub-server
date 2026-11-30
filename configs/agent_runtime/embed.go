// Package agentruntimeconfig builds the agent runtime profiles into the
// binary, so the API and the runner read the same copy whatever their working
// directory is.
package agentruntimeconfig

import "embed"

// Profiles holds every *.json runtime profile in this directory.
//
//go:embed *.json
var Profiles embed.FS
