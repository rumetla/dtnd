//go:build cgosqlite

package store

// Fallback driver, selected with -tags cgosqlite: github.com/mattn/go-sqlite3,
// which wraps the C library through CGo. Use it if the pure-Go port is too
// slow on some platform (ADR 0005, counterargument 1). Needs a C compiler and
// produces a dynamically linked binary.
import _ "github.com/mattn/go-sqlite3"

const driverName = "sqlite3"
