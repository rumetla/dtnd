//go:build !cgosqlite

package store

// Default driver: modernc.org/sqlite, a CGo-free port of SQLite, so dtnd
// stays a static binary (ADR 0005).
import _ "modernc.org/sqlite"

const driverName = "sqlite"
