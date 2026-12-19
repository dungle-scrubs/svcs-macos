package reconcile

// Status is the per-service outcome of an apply run.
type Status int

const (
	// StatusApplied means apply mutated state for this service: wrote the plist,
	// invoked bootout/bootstrap/kickstart, or ran the loaded-state self-heal.
	StatusApplied Status = iota
	// StatusUnchanged means the plist matched and the job was already loaded.
	// No file mutation, no launchctl mutation.
	StatusUnchanged
	// StatusFailed means apply could not complete this service. Error and
	// Reason carry the detail. Other services in the same run continue.
	StatusFailed
	// StatusSkipped means apply intentionally bypassed this service (e.g.,
	// op:// references but no wrapper generator is wired up yet — M8 work).
	StatusSkipped
)

func (s Status) String() string {
	switch s {
	case StatusApplied:
		return "applied"
	case StatusUnchanged:
		return "unchanged"
	case StatusFailed:
		return "failed"
	case StatusSkipped:
		return "skipped"
	}
	return "unknown"
}

// ServiceResult records the per-service outcome.
type ServiceResult struct {
	Name   string
	Status Status
	Error  error  // populated when Status == StatusFailed
	Reason string // human-readable summary, e.g. "loaded-state self-heal"
}

// Result is the aggregate outcome of an apply run.
type Result struct {
	Services map[string]*ServiceResult
	Pruned   []PruneResult // post-apply prune pass; empty on scoped runs

	// PruneScanErr is non-nil when the prune pass could not examine the
	// LaunchAgents dir completely: the directory scan failed (other than the
	// benign not-exist case), or an installed plist could not be read or
	// parsed. The pass is then incomplete: candidates named in the error were
	// never considered for removal and nothing was destroyed on their behalf.
	// Callers must treat the run as failed.
	PruneScanErr error
}

func (r *Result) count(s Status) int {
	if r == nil {
		return 0
	}
	n := 0
	for _, sr := range r.Services {
		if sr.Status == s {
			n++
		}
	}
	return n
}

func (r *Result) AppliedCount() int   { return r.count(StatusApplied) }
func (r *Result) UnchangedCount() int { return r.count(StatusUnchanged) }
func (r *Result) FailedCount() int    { return r.count(StatusFailed) }
func (r *Result) SkippedCount() int   { return r.count(StatusSkipped) }

// PrunedCount counts plists the prune pass actually removed: ActionPruned
// with no error. Failed removals (ActionPruned with Err) are excluded — see
// PruneFailedCount — as are preserves.
func (r *Result) PrunedCount() int {
	if r == nil {
		return 0
	}
	n := 0
	for _, p := range r.Pruned {
		if p.Action == ActionPruned && p.Err == nil {
			n++
		}
	}
	return n
}

// PruneFailedCount counts prune operations that failed: removals that
// errored, plus the scan failure itself when PruneScanErr is set. Any
// non-zero value means the prune pass did not fully succeed and the run
// must be treated as failed.
func (r *Result) PruneFailedCount() int {
	if r == nil {
		return 0
	}
	n := 0
	for _, p := range r.Pruned {
		if p.Action == ActionPruned && p.Err != nil {
			n++
		}
	}
	if r.PruneScanErr != nil {
		n++
	}
	return n
}

// PreservedCount counts installed plists the prune pass examined and
// deliberately left in place (any preserved action).
func (r *Result) PreservedCount() int {
	if r == nil {
		return 0
	}
	n := 0
	for _, p := range r.Pruned {
		if p.Action != ActionPruned {
			n++
		}
	}
	return n
}
