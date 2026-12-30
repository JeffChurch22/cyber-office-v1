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
	mu   sync.Mutex
	refs int
}

// acquireTicketMutex returns a per-(wsRoot, ticketID) in-process mutex unlock
// function, freeing the registry entry when no waiters remain.
func acquireTicketMutex(key string) func() {
	ticketMuRegistryMu.Lock()
	entry, ok := ticketMuRegistry[key]
	if !ok {
		entry = &ticketMuEntry{}
		ticketMuRegistry[key] = entry
	}
	entry.refs++
	ticketMuRegistryMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		ticketMuRegistryMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(ticketMuRegistry, key)
		}
		ticketMuRegistryMu.Unlock()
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
	unlockMem := acquireTicketMutex(key)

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
