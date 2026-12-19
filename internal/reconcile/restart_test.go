// Owns: restart lifecycle regression tests; does NOT own real launchd services.
package reconcile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/dungle-scrubs/svcs-macos/internal/flock"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRestart_WaitsForTeardown(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	svc.RunAtLoad = false
	fx.writeRendered(svc)
	fx.runner.modelTeardown(5)
	if err := fx.apply.Restart(context.Background(), svc.Label); err != nil {
		t.Fatal(err)
	}
	want := []string{"bootout", "print", "print", "print", "print", "print", "print", "bootstrap", "kickstart"}
	if got := fx.runner.allVerbs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("verbs = %v, want %v", got, want)
	}
}

func TestLifecycle_RunAtLoadDoesNotKickstart(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			fx := newFixture(t)
			svc := mkService("hello", "/bin/echo")
			fx.writeRendered(svc)
			fx.runner.modelTeardown(0)
			if restart {
				if err := fx.apply.Restart(context.Background(), svc.Label); err != nil {
					t.Fatal(err)
				}
			} else {
				svc.Args = []string{"changed"}
				res, err := fx.apply.Run(context.Background(), mkConfig(svc), Options{})
				if err != nil {
					t.Fatal(err)
				}
				if sr := res.Services[svc.Name]; sr.Status != StatusApplied {
					t.Fatalf("apply: %v", sr.Error)
				}
			}
			for _, verb := range fx.runner.allVerbs() {
				if verb == "kickstart" {
					t.Fatal("RunAtLoad job was kickstarted after bootstrap")
				}
			}
		})
	}
}

func TestLifecycle_UnloadTimeoutStopsBootstrap(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			fx := newFixture(t)
			svc := mkService("hello", "/bin/echo")
			fx.writeRendered(svc)
			before, err := os.ReadFile(fx.plistPath(svc))
			if err != nil {
				t.Fatal(err)
			}
			fx.apply.UnloadTimeout = 150 * time.Millisecond
			fx.runner.bootout = func(string) (int, string) { return 0, "" }
			fx.runner.print = func(string) (int, string, string) { return 0, "", "" }
			if restart {
				err = fx.apply.Restart(context.Background(), svc.Label)
			} else {
				svc.Args = []string{"changed"}
				var res *Result
				res, err = fx.apply.Run(context.Background(), mkConfig(svc), Options{})
				if err != nil {
					t.Fatal(err)
				}
				if res.Services[svc.Name].Status != StatusFailed {
					t.Fatal("expected failed apply")
				}
				err = res.Services[svc.Name].Error
			}
			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), svc.Label) {
				t.Fatalf("expected labelled timeout, got %v", err)
			}
			verbs := fx.runner.allVerbs()
			if len(verbs) < 2 || verbs[0] != "bootout" {
				t.Fatalf("verbs = %v", verbs)
			}
			for _, verb := range verbs[1:] {
				if verb != "print" {
					t.Fatalf("unexpected %s during teardown timeout", verb)
				}
			}
			after, err := os.ReadFile(fx.plistPath(svc))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("plist changed despite pending teardown")
			}
		})
	}
}

func TestLifecycle_AlreadyUnloadedSkipsWait(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			fx := newFixture(t)
			svc := mkService("hello", "/bin/echo")
			fx.writeRendered(svc)
			fx.runner.bootout = func(string) (int, string) { return launchctl.BootoutExitNotLoaded, launchctl.BootoutStderrNotLoaded }
			fx.runner.bootstrap = func(string) (int, string) { return 0, "" }
			fx.runner.print = func(string) (int, string, string) { return 0, "", "" }
			want := []string{"bootout", "bootstrap"}
			if restart {
				if err := fx.apply.Restart(context.Background(), svc.Label); err != nil {
					t.Fatal(err)
				}
			} else {
				res, err := fx.apply.Run(context.Background(), mkConfig(svc), Options{Force: true})
				if err != nil {
					t.Fatal(err)
				}
				if sr := res.Services[svc.Name]; sr.Status != StatusApplied {
					t.Fatalf("apply: %v", sr.Error)
				}
				want = append(want, "print")
			}
			if got := fx.runner.allVerbs(); !reflect.DeepEqual(got, want) {
				t.Fatalf("verbs = %v, want %v", got, want)
			}
		})
	}
}

func TestRestart_RefusesMissingOrForeignPlist(t *testing.T) {
	for _, installed := range []bool{false, true} {
		t.Run(fmt.Sprintf("installed=%t", installed), func(t *testing.T) {
			fx := newFixture(t)
			svc := mkService("hello", "/bin/echo")
			if installed {
				fx.writeRendered(svc)
				fx.apply.InstallID = "foreign-install"
			}
			if err := fx.apply.Restart(context.Background(), svc.Label); err == nil {
				t.Fatal("expected refusal")
			}
			if len(fx.runner.calls) != 0 {
				t.Fatalf("unexpected calls: %v", fx.runner.calls)
			}
		})
	}
}

func TestRestart_LockContention(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	fx.writeRendered(svc)
	lock, err := flock.Acquire(filepath.Join(fx.stDir, applyLockExt))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if err := fx.apply.Restart(context.Background(), svc.Label); !errors.Is(err, flock.ErrLocked) {
		t.Fatalf("err = %v", err)
	}
	if len(fx.runner.calls) != 0 {
		t.Fatalf("unexpected calls: %v", fx.runner.calls)
	}
}
