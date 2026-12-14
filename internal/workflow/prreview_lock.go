package workflow

import (
	"fmt"
	"sync"
)

// prLock is the lock of one pull request with the number of those holding or
// waiting for it, so that the entry goes away when nobody needs it any more.
type prLock struct {
	mu sync.Mutex
	n  int
}

// lock takes the lock of one pull request (a run that ends and the sweep that
// catches up must not both write the comment and the review of the bot) and
// returns what releases it. The state is read again under the lock, so that the
// second one sees what the first one wrote.
func (p *ReviewPublisher) lock(project string, pr int64) func() {
	key := fmt.Sprintf("%s#%d", project, pr)
	p.mu.Lock()
	if p.locks == nil {
		p.locks = map[string]*prLock{}
	}
	l := p.locks[key]
	if l == nil {
		l = &prLock{}
		p.locks[key] = l
	}
	l.n++
	p.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		p.mu.Lock()
		if l.n--; l.n == 0 {
			delete(p.locks, key)
		}
		p.mu.Unlock()
	}
}
