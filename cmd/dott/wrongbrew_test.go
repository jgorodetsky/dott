package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jgorodetsky/dott/internal/testkit"
)

// intelMachine is a fake Mac with an Apple chip whose brew is the Intel one: a dott built to take
// the fake machine's folder for /usr/local, and its apple folder for /opt/homebrew.
func intelMachine(t *testing.T) (*testkit.Fixture, []string, string) {
	t.Helper()
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("needs a Mac with an Apple chip")
	}
	f, env := machine(t)
	bin := filepath.Join(t.TempDir(), "dott")
	pkg := "github.com/jgorodetsky/dott/internal/kinds."
	build := exec.Command("go", "build", "-o", bin, "-ldflags", "-X "+pkg+"intelPrefix="+f.Root+" -X "+pkg+"applePrefix="+f.Path("apple"), ".")
	build.Env = append(os.Environ(), goEnv...)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return f, env, bin
}

func neverInstalls(t *testing.T, f *testkit.Fixture) {
	t.Helper()
	for _, c := range f.Calls(t) {
		if strings.HasPrefix(c, "brew_install") || strings.HasPrefix(c, "brew_upgrade") || strings.HasPrefix(c, "brew_trust") {
			t.Errorf("the Intel brew ran %s", c)
		}
	}
}

// TestJourneyIntelBrew: on a Mac with an Apple chip, the Intel Homebrew compiles every package or
// refuses. dott says so and what to do, and never installs with it: not from fix everything, the
// item's own fix, or upgrade. The rest of the setup is still fixed.
func TestJourneyIntelBrew(t *testing.T) {
	f, env, bin := intelMachine(t)
	const why, next = "this Mac has an Apple chip, but its Homebrew is the Intel one", "dott#homebrew-for-the-wrong-chip"
	s := open(t, env, 160, 45, bin)
	s.waitScreen(prompt)
	s.enter("fix pkgs")
	s.waitFor(why, 2) // the row, then the answer
	s.waitFor(next, 1)
	s.waitScreen(prompt)
	s.enter("fix everything")
	s.waitFor("left alone: pkgs is blocked: "+why, 1)
	s.answer("Run it? [Y/n/copy]", "")
	s.waitFor("loader: ", 2)
	s.waitScreen(prompt)
	s.enter("upgrade")
	s.waitFor(next, 2)
	s.waitScreen(prompt)
	s.send(esc)
	s.exit()
	neverInstalls(t, f)
	if _, err := os.Stat(f.Path("home/.fx-done")); err != nil {
		t.Error("fix everything didn't fix the rest")
	}
}

// TestIntelBrewStates: the packages are blocked only while one is missing, and once the Apple
// Homebrew is there too, the next step is to put it first in PATH.
func TestIntelBrewStates(t *testing.T) {
	f, env, bin := intelMachine(t)
	look := func() string {
		t.Helper()
		cmd := exec.Command(bin, "--json")
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if out := look(); !strings.Contains(out, "homebrew-for-the-wrong-chip") || strings.Contains(out, "shellenv") {
		t.Fatalf("no Apple brew yet:\n%s", out)
	}
	f.Write(t, "apple/bin/brew", "#!/bin/sh\n")
	if out := look(); !strings.Contains(out, "/apple/bin/brew shellenv") {
		t.Fatalf("the Apple brew is there, but not first:\n%s", out)
	}
	f.Write(t, "brew-installed", "node\ncask fxapp\n")
	if out := look(); strings.Contains(out, "Apple chip") {
		t.Fatalf("every package is installed, so nothing needs you:\n%s", out)
	}
	neverInstalls(t, f)
}

// TestJourneyAddWithIntelBrew: add still lists the package, for the other machines, and says that
// it isn't installed here and why.
func TestJourneyAddWithIntelBrew(t *testing.T) {
	f, env, bin := intelMachine(t)
	s := open(t, env, 160, 45, bin, "add", "brew")
	s.answer("brew package", "ripgrep")
	s.answer("Where should ripgrep be listed?", "1")
	s.answer("Which section?", "1")
	s.waitFor("not installed on this Mac: this Mac has an Apple chip", 1)
	s.answer("Run it? [Y/n/copy]", "")
	s.waitFor("listed ripgrep in ~/dotfiles/Brewfile", 1)
	s.waitScreen(prompt)
	s.send(esc)
	s.exit()
	neverInstalls(t, f)
}
