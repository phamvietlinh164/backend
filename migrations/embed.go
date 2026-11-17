// Package migrations embeds the SQL migration files so the server can apply the
// schema on startup without relying on an external migration tool or the files
// being present on disk at runtime.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
