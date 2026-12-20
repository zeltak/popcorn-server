package organizer

// Compact views for Home Assistant's frequent polling. Unlike State and
// UpkeepState these leave out the per-title lists and do not count as the
// Inbox being viewed.

// UpkeepSummary is UpkeepState without the per-title audit list.
type UpkeepSummary struct {
	Audit      UpkeepAudit `json:"audit"`
	WithIssues int         `json:"withIssues"`
	Unmatched  int         `json:"unmatched"`
	Task       *UpkeepTask `json:"task,omitempty"`
	Last       *UpkeepTask `json:"last,omitempty"`
}

func (s *Service) UpkeepSummary() UpkeepSummary {
	s.upkeep.mu.Lock()
	defer s.upkeep.mu.Unlock()
	out := UpkeepSummary{Audit: s.upkeep.audit}
	for _, t := range s.upkeep.audit.List {
		if t.Missing.total() > 0 {
			out.WithIssues++
		}
		if t.Unmatched {
			out.Unmatched++
		}
	}
	out.Audit.List = nil
	if s.upkeep.task != nil {
		task := *s.upkeep.task
		task.Issues = nil
		if task.Running {
			out.Task = &task
		} else {
			out.Last = &task
		}
	}
	if out.Last == nil && len(s.upkeep.history) > 0 {
		last := s.upkeep.history[0]
		last.Issues = nil
		out.Last = &last
	}
	return out
}

// InboxSummary counts releases waiting in the Inbox by status.
type InboxSummary struct {
	Scanning  bool           `json:"scanning"`
	Matching  bool           `json:"matching"`
	ScannedAt string         `json:"scannedAt,omitempty"`
	Error     string         `json:"error,omitempty"`
	Releases  int            `json:"releases"`
	Counts    map[string]int `json:"counts"`
}

func (s *Service) InboxSummary() InboxSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := InboxSummary{Scanning: s.scanning, Matching: s.matching, Error: s.lastErr, Counts: map[string]int{}}
	if !s.scannedAt.IsZero() {
		out.ScannedAt = s.scannedAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	for _, e := range s.entries {
		out.Counts[e.Status]++
		out.Releases++
	}
	return out
}
