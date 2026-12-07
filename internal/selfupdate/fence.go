package selfupdate

import (
	"errors"
	"sync"
)

// A Fence keeps a program from exiting in the middle of an install. Replacing
// the files of an installation is a series of renames that must all happen or
// all be undone: a process that exits between two of them leaves the
// installation without one of its files. Close refuses the swaps that have not
// begun and waits for the one that has; the zero Fence is open.
type Fence struct {
	mu     sync.Mutex
	closed bool
	swaps  sync.WaitGroup
}

// ErrExiting is the error of an install whose swap was refused because the
// program is exiting (Fence.Close): nothing of the installation was replaced.
var ErrExiting = errors.New("the program is exiting")

// enter reports whether a swap may begin; when it may, leave must follow its
// end. A nil Fence lets every swap begin.
func (f *Fence) enter() bool {
	if f == nil {
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.swaps.Add(1)
	return true
}

func (f *Fence) leave() {
	if f != nil {
		f.swaps.Done()
	}
}

// Close refuses every swap that has not begun, and waits for one that has to
// end with its files placed or put back. It waits without a deadline: the swap
// is renames next to the app, each of which gives up after a few seconds of
// Windows reporting the file in use (retryInUse), and a process cut off in the
// middle of them leaves an installation that cannot start.
func (f *Fence) Close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.swaps.Wait()
}
