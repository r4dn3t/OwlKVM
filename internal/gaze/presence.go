package gaze

import (
	"time"

	"lankvm/internal/config"
)

type PresenceEvent int

const (
	PresenceNone PresenceEvent = iota
	PresenceLock
	PresenceWake
)

// PresenceState tracks whether the enrolled owner is present at the desk,
// emitting PresenceLock after LockAfterSec absent/unrecognized and PresenceWake on return.
type PresenceState struct {
	cfg           config.PresenceConfig
	lastSeenOwner time.Time
	initialized   bool
	locked        bool
}

func NewPresenceState(cfg config.PresenceConfig) *PresenceState {
	if cfg.LockAfterSec <= 0 {
		cfg.LockAfterSec = 20
	}
	return &PresenceState{cfg: cfg}
}

func (p *PresenceState) IsLocked() bool {
	return p.locked
}

func (p *PresenceState) Update(s Sample, now time.Time) PresenceEvent {
	if !p.cfg.Enabled {
		return PresenceNone
	}
	if !p.initialized {
		p.initialized = true
		p.lastSeenOwner = now
	}

	ownerPresent := s.FaceFound && (!s.FaceEnrolled || s.OwnerMatched)
	if ownerPresent {
		p.lastSeenOwner = now
		if p.locked {
			p.locked = false
			return PresenceWake
		}
		return PresenceNone
	}

	if !p.locked && now.Sub(p.lastSeenOwner) >= time.Duration(p.cfg.LockAfterSec)*time.Second {
		p.locked = true
		return PresenceLock
	}
	return PresenceNone
}
