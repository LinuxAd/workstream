package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ClaudeLimitWindow is one utilization bucket reported by Claude Code's
// rate_limit_event stream message. Utilization is a fraction from 0 to 1.
type ClaudeLimitWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    int64   `json:"resets_at,omitempty"`
}

// ClaudeUsage is the latest subscription usage and rate-limit snapshot
// observed from Claude Code's stream-json output.
type ClaudeUsage struct {
	UpdatedAt       time.Time                    `json:"updated_at"`
	Status          string                       `json:"status,omitempty"`
	RateLimitType   string                       `json:"rate_limit_type,omitempty"`
	Utilization     *float64                     `json:"utilization,omitempty"`
	ResetsAt        int64                        `json:"resets_at,omitempty"`
	OverageStatus   string                       `json:"overage_status,omitempty"`
	OverageResetsAt int64                        `json:"overage_resets_at,omitempty"`
	IsUsingOverage  bool                         `json:"is_using_overage,omitempty"`
	FiveHour        *ClaudeLimitWindow           `json:"five_hour,omitempty"`
	SevenDay        *ClaudeLimitWindow           `json:"seven_day,omitempty"`
	Windows         map[string]ClaudeLimitWindow `json:"windows,omitempty"`
}

type rawRateLimitInfo struct {
	Status          string   `json:"status"`
	RateLimitType   string   `json:"rateLimitType"`
	Utilization     *float64 `json:"utilization"`
	ResetsAt        int64    `json:"resetsAt"`
	OverageStatus   string   `json:"overageStatus"`
	OverageResetsAt int64    `json:"overageResetsAt"`
	IsUsingOverage  bool     `json:"isUsingOverage"`
	UnifiedWindows  map[string]struct {
		Utilization *float64 `json:"utilization"`
		ResetsAt    int64    `json:"resetsAt"`
	} `json:"unifiedWindows"`
}

func parseClaudeRateLimit(raw json.RawMessage, now time.Time) (ClaudeUsage, bool) {
	if len(raw) == 0 {
		return ClaudeUsage{}, false
	}
	var info rawRateLimitInfo
	if json.Unmarshal(raw, &info) != nil {
		return ClaudeUsage{}, false
	}
	if info.Status == "" && info.Utilization == nil && len(info.UnifiedWindows) == 0 {
		return ClaudeUsage{}, false
	}
	u := ClaudeUsage{
		UpdatedAt:       now.UTC(),
		Status:          info.Status,
		RateLimitType:   info.RateLimitType,
		Utilization:     info.Utilization,
		ResetsAt:        info.ResetsAt,
		OverageStatus:   info.OverageStatus,
		OverageResetsAt: info.OverageResetsAt,
		IsUsingOverage:  info.IsUsingOverage,
	}
	for name, w := range info.UnifiedWindows {
		if w.Utilization == nil {
			continue
		}
		win := ClaudeLimitWindow{Utilization: *w.Utilization, ResetsAt: w.ResetsAt}
		switch name {
		case "five_hour":
			cp := win
			u.FiveHour = &cp
		case "seven_day":
			cp := win
			u.SevenDay = &cp
		default:
			if u.Windows == nil {
				u.Windows = map[string]ClaudeLimitWindow{}
			}
			u.Windows[name] = win
		}
	}
	// If Claude only reported a top-level utilization for the active window,
	// populate that bucket when it isn't already present in unifiedWindows.
	if info.Utilization != nil {
		win := ClaudeLimitWindow{Utilization: *info.Utilization, ResetsAt: info.ResetsAt}
		switch info.RateLimitType {
		case "five_hour":
			if u.FiveHour == nil {
				u.FiveHour = &win
			}
		case "seven_day":
			if u.SevenDay == nil {
				u.SevenDay = &win
			}
		}
	}
	return u, true
}

// ClaudeUsageStore keeps the latest observed Claude Code usage snapshot on disk.
type ClaudeUsageStore struct {
	mu     sync.Mutex
	path   string
	latest *ClaudeUsage
}

// OpenClaudeUsage loads any previously saved snapshot from home.
func OpenClaudeUsage(home string) *ClaudeUsageStore {
	s := &ClaudeUsageStore{path: filepath.Join(home, "claude-usage.json")}
	if data, err := os.ReadFile(s.path); err == nil {
		var u ClaudeUsage
		if json.Unmarshal(data, &u) == nil && !u.UpdatedAt.IsZero() {
			s.latest = &u
		}
	}
	return s
}

// Get returns a copy of the latest snapshot, or nil if none has been seen yet.
func (s *ClaudeUsageStore) Get() *ClaudeUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest == nil {
		return nil
	}
	cp := *s.latest
	if cp.FiveHour != nil {
		w := *cp.FiveHour
		cp.FiveHour = &w
	}
	if cp.SevenDay != nil {
		w := *cp.SevenDay
		cp.SevenDay = &w
	}
	if cp.Utilization != nil {
		v := *cp.Utilization
		cp.Utilization = &v
	}
	if len(cp.Windows) > 0 {
		m := make(map[string]ClaudeLimitWindow, len(cp.Windows))
		for k, v := range cp.Windows {
			m[k] = v
		}
		cp.Windows = m
	}
	return &cp
}

// Record saves a newly observed usage snapshot.
func (s *ClaudeUsageStore) Record(u ClaudeUsage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.UpdatedAt.IsZero() {
		u.UpdatedAt = time.Now().UTC()
	}
	cp := u
	s.latest = &cp
	if s.path == "" {
		return
	}
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.path), 0o755)
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, s.path)
	}
}
