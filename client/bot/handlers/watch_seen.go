package handlers

import "sync"

// watchLiveSeenClaimCap bounds the per-watch claim set. The set only needs to
// cover the messages observed between process start and the end of catch-up;
// once the cap is reached claims stop being recorded (a duplicate save is
// preferable to dropping the message).
const watchLiveSeenClaimCap = 4096

// watchLiveSeen deduplicates live and catch-up intake by exact message ID.
// The old overlap guard compared each backfill message against the live cursor,
// so one live post during catch-up advanced the cursor past the whole collected
// backlog and silently dropped it. Claims are exact, so unrelated older
// messages are never skipped; the set is cleared per watch when catch-up ends.
type watchLiveSeen struct {
	mu      sync.Mutex
	byWatch map[uint]map[int64]struct{}
}

var watchLiveSeenSet = &watchLiveSeen{byWatch: make(map[uint]map[int64]struct{})}

// claim records msgID as owned by the caller. It reports false when the ID was
// already claimed by the other intake path (or an earlier delivery).
func (s *watchLiveSeen) claim(watchID uint, msgID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := s.byWatch[watchID]
	if ids == nil {
		ids = make(map[int64]struct{})
		s.byWatch[watchID] = ids
	}
	if _, ok := ids[msgID]; ok {
		return false
	}
	if len(ids) >= watchLiveSeenClaimCap {
		// Do not record (bounded memory) but let the message through.
		return true
	}
	ids[msgID] = struct{}{}
	return true
}

// reset drops the claims of one watch. Called when that watch's catch-up run
// finishes; afterwards the live path alone decides, as before.
func (s *watchLiveSeen) reset(watchID uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byWatch, watchID)
}

// held reports whether msgID is currently claimed for the watch (tests).
func (s *watchLiveSeen) held(watchID uint, msgID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.byWatch[watchID][msgID]
	return ok
}
