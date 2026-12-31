package territory

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

var (
	ticketMuRegistryMu sync.Mutex
	ticketMuRegistry   = make(map[string]*ticketMuEntry)
)

type ticketMuEntry struct {
	ch   chan struct{}
	refs int
}

func releaseTicketMutexRef(key string, entry *ticketMuEntry) {
	ticketMuRegistryMu.Lock()
	entry.refs--
	if entry.refs == 0 {
		delete(ticketMuRegistry, key)
	}
	ticketMuRegistryMu.Unlock()
}

// acquireTicketMutex acquires a cancelable per-(wsRoot, ticketID) in-process
// lock, freeing the registry entry when no waiters remain.
func acquireTicketMutex(ctx context.Context, key string) (func(), error) {
	ticketMuRegistryMu.Lock()
	entry, ok := ticketMuRegistry[key]
	if !ok {
		entry = &ticketMuEntry{ch: make(chan struct{}, 1)}
		ticketMuRegistry[key] = entry
	}
	entry.refs++
	ticketMuRegistryMu.Unlock()

	var done <-chan struct{}
	if ctx != nil {
		done = ctx.Done()
	}
	select {
	case entry.ch <- struct{}{}:
		return func() {
			<-entry.ch
			releaseTicketMutexRef(key, entry)
		}, nil
	case <-done:
		releaseTicketMutexRef(key, entry)
		return nil, ctx.Err()
	}
}

// lockTicketOperation serializes contractor disk and grant lifecycle operations
// for (wsRoot, ticketID) across both goroutines/managers in this process and
// separate OS processes using an advisory OS file lock under
// .office/locks/contractor-<ticketID>.lock.
func lockTicketOperation(ctx context.Context, wsRoot, ticketID string) (func(), error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	key := wsRoot + "\x00" + ticketID
	unlockMem, err := acquireTicketMutex(ctx, key)
	if err != nil {
		return nil, err
	}

	lockDir, err := ensureRealDir(wsRoot, ".office", "locks")
	if err != nil {
		unlockMem()
		return nil, err
	}
	lockPath := filepath.Join(lockDir, "contractor-"+ticketID+".lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		unlockMem()
		return nil, fmt.Errorf("territory: open contractor lock %q: %w", lockPath, err)
	}

	if err := lockFileExclusive(ctx, f); err != nil {
		_ = f.Close()
		unlockMem()
		return nil, fmt.Errorf("territory: acquire contractor lock %q: %w", lockPath, err)
	}

	return func() {
		_ = unlockFile(f)
		_ = f.Close()
		unlockMem()
	}, nil
}
