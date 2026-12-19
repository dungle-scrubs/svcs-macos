// Package fragments loads the svcs fragment directory: one YAML file per
// writer under ~/.config/svcs/fragments/<name>.yml, applied as a union.
//
// Owns: directory scan, per-fragment parse via config.Parse, invalid-fragment
// isolation, duplicate service-name detection, duplicate-label detection,
// union construction with per-service fragment provenance.
// Does NOT own: plist rendering, launchctl, apply orchestration.
package fragments

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

// InvalidFragment records a fragment that failed to load. Its services are
// left as they are on disk — never pruned — and the other fragments still
// apply (RFC § svcs: isolate a bad fragment).
type InvalidFragment struct {
	Fragment string // file stem, e.g. "fleet"
	Path     string // absolute path to the offending file
	Err      error  // parse/validation failure
}

// DuplicateService records a service name defined in more than one valid
// fragment. The service is skipped in BOTH fragments and reported, so an app
// cannot go live while its old definition remains.
type DuplicateService struct {
	Name      string
	Fragments []string // file stems, sorted
}

// LabelConflict records a resolved launchd label (explicit or defaulted)
// claimed by multiple services. Apply skips every claimant.
type LabelConflict struct {
	Label     string   // resolved label, e.g. "com.svcs.sync"
	Names     []string // colliding service names, sorted
	Fragments []string // defining fragment stems, aligned with Names
}

// LoadResult is the outcome of loading a fragment directory.
type LoadResult struct {
	Config     *config.Config     // union of valid fragments; duplicates excluded
	Warnings   []config.Warning   // aggregated parse warnings from valid fragments
	Valid      []string           // file stems of fragments that loaded cleanly, sorted
	Invalid    []InvalidFragment  // fragments that failed parse/validation, sorted by name
	Duplicates []DuplicateService // names present in 2+ valid fragments, sorted
	Conflicts  []LabelConflict    // labels claimed by 2+ surviving services, sorted by label
}

// FragmentNames returns the stems of every fragment file found (valid and
// invalid). Used by callers that need to distinguish "fragment gone" from
// "fragment broken".
func (lr *LoadResult) FragmentNames() []string {
	names := make([]string, 0, len(lr.Valid)+len(lr.Invalid))
	names = append(names, lr.Valid...)
	for _, f := range lr.Invalid {
		names = append(names, f.Fragment)
	}
	return names
}

// HasFragment reports whether a fragment with the given stem was seen at all.
func (lr *LoadResult) HasFragment(name string) bool {
	for _, f := range lr.Valid {
		if f == name {
			return true
		}
	}
	for _, f := range lr.Invalid {
		if f.Fragment == name {
			return true
		}
	}
	return false
}

// ErrNoFragmentsDir reports that the fragments directory itself is missing.
var ErrNoFragmentsDir = errors.New("fragments directory does not exist")

// LoadDir reads every *.yml / *.yaml file in dir, parses each independently,
// and merges the valid ones into one union Config.
//
// A directory-level failure (missing dir, unreadable dir) returns an error.
// Per-file failures are isolated: the fragment lands in Invalid and the rest
// still load. A service name defined in two valid fragments is removed from
// the union and recorded in Duplicates. A resolved label claimed by two or
// more surviving services removes every claimant from the union and records
// a LabelConflict.
func LoadDir(dir string) (*LoadResult, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve fragments dir: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNoFragmentsDir, dir)
		}
		return nil, fmt.Errorf("read fragments dir %s: %w", dir, err)
	}

	lr := &LoadResult{Config: &config.Config{Version: 1, Services: map[string]*config.Service{}}}
	seenIn := map[string][]string{} // service name -> defining fragments (valid only)

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yml" && ext != ".yaml" {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		path := filepath.Join(dir, e.Name())

		data, err := os.ReadFile(path)
		if err != nil {
			lr.Invalid = append(lr.Invalid, InvalidFragment{Fragment: stem, Path: path, Err: fmt.Errorf("read: %w", err)})
			continue
		}
		cfg, warns, err := config.Parse(data)
		if err != nil {
			lr.Invalid = append(lr.Invalid, InvalidFragment{Fragment: stem, Path: path, Err: err})
			continue
		}
		lr.Valid = append(lr.Valid, stem)
		lr.Warnings = append(lr.Warnings, warns...)
		for name, svc := range cfg.Services {
			svc.Fragment = stem
			svc.FragmentPath = path
			seenIn[name] = append(seenIn[name], stem)
			// First writer wins provisionally; duplicate detection below
			// removes the name from the union entirely.
			if _, dup := lr.Config.Services[name]; !dup {
				lr.Config.Services[name] = svc
			}
		}
	}

	// Duplicate names are excluded from the union and reported.
	for name, frags := range seenIn {
		if len(frags) > 1 {
			delete(lr.Config.Services, name)
			sort.Strings(frags)
			lr.Duplicates = append(lr.Duplicates, DuplicateService{Name: name, Fragments: frags})
		}
	}

	// Check resolved labels after excluding duplicate service names.
	labelOwners := map[string][]string{} // resolved label -> service names
	for name, svc := range lr.Config.Services {
		labelOwners[svc.Label] = append(labelOwners[svc.Label], name)
	}
	for label, names := range labelOwners {
		if len(names) < 2 {
			continue
		}
		sort.Strings(names)
		fragStems := make([]string, len(names))
		for i, name := range names {
			fragStems[i] = lr.Config.Services[name].Fragment
			delete(lr.Config.Services, name)
		}
		lr.Conflicts = append(lr.Conflicts, LabelConflict{Label: label, Names: names, Fragments: fragStems})
	}

	sort.Strings(lr.Valid)
	sort.Slice(lr.Invalid, func(i, j int) bool { return lr.Invalid[i].Fragment < lr.Invalid[j].Fragment })
	sort.Slice(lr.Duplicates, func(i, j int) bool { return lr.Duplicates[i].Name < lr.Duplicates[j].Name })
	sort.Slice(lr.Conflicts, func(i, j int) bool { return lr.Conflicts[i].Label < lr.Conflicts[j].Label })

	return lr, nil
}
