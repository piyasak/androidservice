// Package db embeds the SQL migrations so binaries carry their schema.
package db

import "embed"

// Migrations holds db/migrations/*.sql, applied in lexical order.
//
//go:embed migrations/*.sql
var Migrations embed.FS
