// Package store provides the SQLite state database and append-only event log
// for Cyber Office. It uses modernc.org/sqlite (pure Go, no CGO) in WAL mode
// so one writer and many readers can work safely at the same time.
//
// Store is a trusted-caller persistence library: callers own actor identity,
// authorization, and multi-row workflows (such as debiting a knock ledger when
// creating a knock). Consumers that replay events should checkpoint by
// EventCursor.Seq, not by timestamp.
package store
