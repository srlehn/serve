package webui

import "sync"

// partMemory remembers where the streams of a file stopped, so that a
// new request for the same file goes on with parts its receiver has not
// seen yet instead of starting again at part 0. Parts are the same for
// every symbol plan, so a request with other colors or error
// correction goes on too, and the receiver keeps its progress.
type partMemory struct {
	mu   sync.Mutex
	next map[uint32]uint64 // by file ID
}

func (m *partMemory) first(fileID uint32) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.next[fileID]
}

func (m *partMemory) sent(fileID uint32, next uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.next == nil {
		m.next = make(map[uint32]uint64)
	}
	m.next[fileID] = next
}
