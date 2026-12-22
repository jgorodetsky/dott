package kinds

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/jgorodetsky/dott/internal/engine"
	"github.com/jgorodetsky/dott/internal/env"
	"github.com/jgorodetsky/dott/internal/manifest"
)

// Brew installs the packages a Brewfile lists. Each package is a part; a package can belong
// to an optional group (awscli to aws, say), so it is only installed when that group is on.
type Brew struct{}

// Package is one brew or cask line of a Brewfile.
type Package struct {
	Kind    string // brew, cask
	Name    string // as written: hashicorp/tap/terraform
	Short   string // terraform
	Section string // the "# section" heading above it
	Desc    string // the comment after it
	Trusted bool   // trusted: true, for a formula or cask from a tap
}

var (
	brewLine = regexp.MustCompile(`^(brew|cask)\s+"([^"]+)"(.*?)(\s+#\s*(.*))?$`)
	tapLine  = regexp.MustCompile(`^tap\s+"([^"]+)"`)
	heading  = regexp.MustCompile(`^#\s+([a-z][a-z-]*)\s*$`)
)

// ParseBrewfile reads the packages and taps of a Brewfile, the same lines the old installer read.
func ParseBrewfile(p string) ([]Package, []string, error) {
	ls, ok, err := readLines(p)
	if err != nil || !ok {
		return nil, nil, fmt.Errorf("no Brewfile at %s", p)
	}
	var pkgs []Package
	var taps []string
	sec := "misc"
	for _, l := range ls {
		if m := heading.FindStringSubmatch(l); m != nil {
			sec = m[1]
		} else if m := tapLine.FindStringSubmatch(l); m != nil {
			taps = append(taps, m[1])
		} else if m := brewLine.FindStringSubmatch(l); m != nil {
			short := m[2][strings.LastIndex(m[2], "/")+1:]
			desc := strings.TrimSpace(m[5])
			if desc == "" {
				desc = short
			}
			pkgs = append(pkgs, Package{m[1], m[2], short, sec, desc, strings.Contains(m[3], "trusted: true")})
		}
	}
	return pkgs, taps, nil
}

// The folders Homebrew lives in on an Intel Mac and on one with an Apple chip. Tests build dott
// with other ones (go build -ldflags -X).
var (
	intelPrefix = "/usr/local"
	applePrefix = "/opt/homebrew"
)

// BrewPath finds brew even when PATH doesn't have it yet (a fresh Mac, a launchd shell).
func BrewPath() string {
	if p, err := exec.LookPath("brew"); err == nil {
		return p
	}
	for _, p := range []string{applePrefix + "/bin/brew", intelPrefix + "/bin/brew", "/home/linuxbrew/.linuxbrew/bin/brew"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// WrongBrew says why the brew that dott found can't install here and what to do about it, or
// nothing when it can. On a Mac with an Apple chip, the Intel Homebrew refuses to install, or,
// through Rosetta, takes the Mac for an Intel one, which has no ready-made builds any more.
func WrongBrew(e *env.Env) (why, next string) {
	if !e.AppleChip || !strings.HasPrefix(BrewPath(), intelPrefix+"/") {
		return "", ""
	}
	why = "this Mac has an Apple chip, but its Homebrew is the Intel one (" + intelPrefix + "), which refuses to install or compiles every package for hours"
	next = "install the Apple one: https://github.com/jgorodetsky/dott#homebrew-for-the-wrong-chip"
	if b := applePrefix + "/bin/brew"; exists(b) {
		next = `put the Apple one first in PATH: eval "$(` + b + ` shellenv)"`
	}
	return why, next
}

// WouldCompile asks brew which of these formulae, and of what they need, it would build from
// source. Its dry run installs nothing but takes seconds, so this is for a plan, not for a look.
// It asks only about homebrew/core: brew adds the tap of any other name, and counts none of them.
func WouldCompile(c *engine.Ctx, formulae []string) []string {
	var core []string
	for _, n := range formulae {
		if !strings.Contains(n, "/") {
			core = append(core, n)
		}
	}
	b := BrewPath()
	if b == "" || len(core) == 0 {
		return nil
	}
	return c.Shared("brew:compiles:"+strings.Join(core, " "), func() any {
		fmt.Fprintln(c.Out, "asking brew what it would do…")
		out, _, err := c.Run(nil, append([]string{"env", "HOMEBREW_NO_AUTO_UPDATE=1", b, "install", "--dry-run", "--formula"}, core...), 2*time.Minute)
		if err != nil {
			return []string(nil) // no answer is no warning; the install itself says what is wrong
		}
		return Compiles(out)
	}).([]string)
}

var compileHead = regexp.MustCompile(`^==> \d+ homebrew/core formulae? that would build from source$`)

// Compiles lists the packages that brew's dry run says it would build from source.
func Compiles(dryRun string) []string {
	var names []string
	in := false
	for _, l := range strings.Split(dryRun, "\n") {
		f := strings.Fields(l)
		switch {
		case compileHead.MatchString(l):
			in = true
		case len(f) != 1:
			in = false // the next heading, or a warning
		case in:
			names = append(names, f[0])
		}
	}
	return names
}

// CompileNote is the plan line that says brew would compile these packages.
func CompileNote(names []string) string {
	n, them := fmt.Sprintf("%d packages", len(names)), "them"
	if len(names) == 1 {
		n, them = "1 package", "it"
	}
	some := strings.Join(names, ", ")
	if len(names) > 5 {
		some = fmt.Sprintf("%s and %d more", strings.Join(names[:4], ", "), len(names)-4)
	}
	return "⚠ brew has no ready-made build of " + n + " for this Mac, so it compiles " + them + ", which can take hours: " + some
}

type installed struct {
	ok       bool
	formulae map[string]string // name -> version
	casks    map[string]bool
}

// list asks brew once per run what is installed. brew list only reads.
func list(c *engine.Ctx) installed {
	return c.Shared("brew:installed", func() any {
		b := BrewPath()
		if b == "" {
			return installed{}
		}
		in := installed{ok: true, formulae: map[string]string{}, casks: map[string]bool{}}
		out, code, err := c.Run(nil, []string{b, "list", "--formula", "--versions"}, 15*time.Second)
		if err != nil || code != 0 {
			return installed{}
		}
		for _, l := range strings.Split(out, "\n") {
			if f := strings.Fields(l); len(f) >= 2 {
				in.formulae[f[0]] = f[len(f)-1]
			}
		}
		out, _, _ = c.Run(nil, []string{b, "list", "--cask", "-1"}, 15*time.Second)
		for _, l := range strings.Fields(out) {
			in.casks[l] = true
		}
		return in
	}).(installed)
}

// Has says whether a formula or cask is installed (for needs = ["brew:NAME"]).
func (Brew) Has(c *engine.Ctx, name string) bool {
	in := list(c)
	short := name[strings.LastIndex(name, "/")+1:]
	_, f := in.formulae[short]
	return f || in.casks[short]
}

func pkgState(c *engine.Ctx, it *manifest.Item, p Package, in installed) (engine.State, string, string) {
	if g := it.PackageGroups[p.Short]; g != "" && !c.Cfg.Groups[g] {
		if v, ok := in.formulae[p.Short]; ok {
			return engine.Off, "optional (" + g + "), installed anyway (" + v + ")", "turn on " + g
		}
		return engine.Off, "optional (" + g + "): off on this Mac", "turn on " + g
	}
	if p.Kind == "cask" {
		if in.casks[p.Short] {
			return engine.OK, "brew cask " + p.Short, ""
		}
		if app := it.OutsideBrew[p.Short]; app != "" && exists(c.Env.Expand(app)) {
			return engine.OK, c.Env.Short(c.Env.Expand(app)) + " (installed outside brew)", ""
		}
		return engine.Drift, "not installed", "brew install --cask " + p.Short
	}
	if v, ok := in.formulae[p.Short]; ok {
		return engine.OK, p.Desc + " (" + v + ")", ""
	}
	return engine.Drift, "not installed", "brew install " + p.Name
}

func (Brew) Detect(c *engine.Ctx, it *manifest.Item) engine.Status {
	pkgs, _, err := ParseBrewfile(c.Path(it.Brewfile))
	if err != nil {
		return status(engine.Blocked, err.Error(), "check the repo")
	}
	in := list(c)
	if !in.ok {
		return status(engine.Blocked, "Homebrew is not installed", "install Homebrew first: see brew.sh")
	}
	var parts []engine.Status
	for _, p := range pkgs {
		st, detail, fix := pkgState(c, it, p, in)
		s := part(it.ID, p.Short, st, detail, fix)
		s.Section, s.Desc = p.Section, p.Desc
		parts = append(parts, s)
	}
	s := engine.Status{Parts: parts}
	s.State, s.Detail, s.Fix = engine.Roll(parts)
	if why, next := WrongBrew(c.Env); why != "" {
		for i := range parts {
			if p := &parts[i]; p.State == engine.Drift {
				p.State, p.Detail, p.Fix = engine.Blocked, p.Detail+"; "+why, next
				if !c.Cfg.IsOff(p.ID) {
					s.State, s.Detail, s.Fix = engine.Blocked, why, next
				}
			}
		}
	}
	return s
}

func (Brew) Plan(c *engine.Ctx, it *manifest.Item, s engine.Status, name string, replace bool) ([]engine.Change, error) {
	pkgs, _, err := ParseBrewfile(c.Path(it.Brewfile))
	if err != nil {
		return nil, err
	}
	b := BrewPath()
	if b == "" {
		return nil, fmt.Errorf("brew is not installed (see brew.sh)")
	}
	if why, next := WrongBrew(c.Env); why != "" {
		return nil, fmt.Errorf("%s; next: %s", why, next)
	}
	in := list(c)
	var formulae, casks, trustF, trustC []string
	for _, p := range pkgs {
		if name != "" && p.Short != name {
			continue
		}
		if st, _, _ := pkgState(c, it, p, in); st != engine.Drift {
			continue
		}
		if p.Kind == "cask" {
			casks = append(casks, p.Name)
			if p.Trusted {
				trustC = append(trustC, p.Name)
			}
		} else {
			formulae = append(formulae, p.Name)
			if p.Trusted {
				trustF = append(trustF, p.Name)
			}
		}
	}
	var out []engine.Change
	trust := func(flag, what string, names []string) {
		if len(names) == 0 {
			return
		}
		argv := append([]string{b, "trust", flag}, names...)
		out = append(out, engine.Change{
			Summary: "trust " + strings.Join(names, ", ") + " (Homebrew 6+ loads a tap's " + what + " only once you trust it)",
			Shell:   engine.Quote(argv...),
			Do:      func(x *engine.Exec) error { return x.Stream(argv) },
		})
	}
	trust("--formula", "formula", trustF)
	trust("--cask", "app", trustC)
	if len(formulae) > 0 {
		if names := WouldCompile(c, formulae); len(names) > 0 {
			out = append(out, engine.Change{Summary: CompileNote(names)})
		}
		argv := append([]string{b, "install", "--formula"}, formulae...)
		out = append(out, engine.Change{
			Summary: "brew install --formula " + strings.Join(formulae, " "),
			Shell:   engine.Quote(argv...),
			Do:      func(x *engine.Exec) error { return x.Stream(argv) },
		})
	}
	if len(casks) > 0 {
		argv := append([]string{b, "install", "--cask", "--adopt"}, casks...)
		out = append(out, engine.Change{
			Summary: "brew install --cask --adopt " + strings.Join(casks, " ") + " (--adopt: an app you already have is taken over, not copied again)",
			Shell:   engine.Quote(argv...),
			Do:      func(x *engine.Exec) error { return x.Stream(argv) },
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("nothing to install")
	}
	return out, nil
}
