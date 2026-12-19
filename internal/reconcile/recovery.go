// Owns recovery after a failed replacement. Never launches a one-shot task.
package reconcile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/dungle-scrubs/svcs-macos/internal/atomic"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
)

type previousInstall struct {
	label, plistPath, wrapperPath string
	plist, wrapper                []byte
	rewritePlist, rewriteWrapper  bool
	wasLoaded                     bool
}

func (p previousInstall) restoreFiles() error {
	var errs []error
	if p.rewriteWrapper {
		var err error
		if p.wrapper != nil {
			err = atomic.WriteFile(p.wrapperPath, p.wrapper, 0o700)
		} else {
			err = os.Remove(p.wrapperPath)
			if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("restore wrapper: %w", err))
		}
	}
	if p.rewritePlist {
		if err := atomic.WriteFile(p.plistPath, p.plist, plistMode); err != nil {
			errs = append(errs, fmt.Errorf("restore plist: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (p previousInstall) restore(ctx context.Context, a *Apply, sr *ServiceResult) {
	if err := p.restoreFiles(); err != nil {
		sr.Error = errors.Join(sr.Error, err)
		sr.Reason += ", file recovery failed, not loaded"
		return
	}
	if p.plist == nil {
		return
	}
	sr.Reason += " after unload, previous files restored"
	if !p.wasLoaded || !restartableDaemon(p.plist) {
		sr.Reason += ", not loaded"
		return
	}
	if err := a.LaunchCtl.Bootstrap(ctx, p.plistPath); err != nil {
		sr.Error = errors.Join(sr.Error, fmt.Errorf("reload previous job: %w", err))
		sr.Reason += ", reload failed"
	}
	state, _, err := a.LaunchCtl.Print(ctx, p.label)
	switch {
	case err != nil:
		sr.Reason += ", load state unknown"
		sr.Error = errors.Join(sr.Error, err)
	case state == launchctl.StateLoaded:
		sr.Reason += ", previous daemon loaded"
	default:
		sr.Reason += ", not loaded"
	}
}
