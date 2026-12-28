// Package migrations embeds the plain .sql migration files so the server can
// apply them at startup without shipping the filesystem separately.
package migrations

import "embed"

// FS holds every migration file in this directory.
//
//go:embed *.sql
var FS embed.FS
