package selfupdate

import (
	"errors"
	"sync"
)

// A Fence keeps a program from exiting in the middle of an install. Replacing
// the files of an installation is a series of renames that must all happen or
// all be undone: a process that exits between two of them leaves the
// installation without one of its files. Refuse turns away the swaps that have
// not begun and Close also waits for the one that has; the zero Fence is open.
type Fence struct {
	mu     sync.Mutex
	closed bool
	swaps  sync.WaitGroup
}

// ErrExiting is the error of an install whose swap was refused because the
// program is exiting (Fence.Close): nothing of the installation was replaced.
var ErrExiting = errors.New("the program is exiting")

// Enter reports whether a swap may begin; when it may, leave must be called at
// its end. A nil Fence lets every swap begin.
func (f *Fence) Enter() (leave func(), ok bool) {
	if f == nil {
		return func() {}, true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, false
	}
	f.swaps.Add(1)
	return f.swaps.Done, true
}

// Refuse turns away every swap that has not begun, without waiting for the one
// that has: the moment a quit is accepted, so that none begins while the rest
// of the shutdown runs. It is safe to call again.
func (f *Fence) Refuse() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

// Close refuses every swap that has not begun, and waits for one that has to
// end with its files placed or put back. It waits without a deadline: the swap
// is renames next to the app, each of which gives up after a few seconds of
// Windows reporting the file in use (retryInUse), and a process cut off in the
// middle of them leaves an installation that cannot start.
func (f *Fence) Close() {
	f.Refuse()
	f.swaps.Wait()
}
