// Package store provides the SQLite state database and append-only event log
// for Cyber Office. It uses modernc.org/sqlite (pure Go, no CGO) in WAL mode
// so one writer and many readers can work safely at the same time.
package store
