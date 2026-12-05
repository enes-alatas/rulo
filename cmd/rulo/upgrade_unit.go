package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// hubUnit is what `spool upgrade` reads out of the systemd unit that runs
// the hub (ADR-0057): the binary it starts and the flags that say
// where the rest is, so any layout upgrades the same (#885).
type hubUnit struct {
	Name             string
	Bin              string // ExecStart's path
	HookBin          string // --hook-bin, or rulo-hook or spool-hook beside Bin
	GitHubBin        string // --github-bin, or rulo-github or spool-github beside Bin
	DataDir          string // --data-dir
	Listen           string // --listen, for the health check
	WorkstationImage string // --workstation-image, or its default
	EgressImage      string // --egress-image, or its default
	User             string // User=, "" for root

	// Manual is a hub no unit runs (#1311): started by hand, found by the
	// process that holds its database, and started again by the operator.
	Manual bool
	// Start is the command line the operator started a manual hub with,
	// as ps reads it, for them to type again; nil when none was running.
	Start []string

	// runAs is the name the hub is run as, rulo or spool (nameOf), and
	// workstationNamed and egressNamed say its command line names that
	// image: settleDefaultImages picks the others.
	runAs                         string
	workstationNamed, egressNamed bool
}

// parseUnit reads `systemctl show <unit> -p ExecStart -p User` output.
// ExecStart comes as `{ path=… ; argv[]=… ; … }`; a unit with more than
// one ExecStart, or none, is refused rather than guessed at.
func parseUnit(name, show string) (hubUnit, error) {
	unit := hubUnit{Name: name, Listen: "127.0.0.1:8080"}
	var execStarts []string
	for line := range strings.SplitSeq(show, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		switch {
		case !ok:
		case key == "User":
			unit.User = value
		case key == "ExecStart" && value != "":
			execStarts = append(execStarts, value)
		}
	}
	if len(execStarts) != 1 {
		return hubUnit{}, fmt.Errorf("unit %s: found %d ExecStart lines; want exactly one (is the unit installed? systemctl status %s; a hub started by hand upgrades with --no-unit)", name, len(execStarts), name)
	}
	path, argv, err := parseExecStart(execStarts[0])
	if err != nil {
		return hubUnit{}, fmt.Errorf("unit %s: %w", name, err)
	}
	unit.Bin = path
	unit.defaultImages(argv[0])
	if err := unit.readFlags(argv); err != nil {
		return hubUnit{}, fmt.Errorf("unit %s: %w", name, err)
	}
	if unit.DataDir == "" {
		return hubUnit{}, fmt.Errorf("unit %s: ExecStart names no --data-dir; add it to the unit so the upgrade backs up the right directory", name)
	}
	if !filepath.IsAbs(unit.Bin) || !filepath.IsAbs(unit.DataDir) {
		return hubUnit{}, fmt.Errorf("unit %s: the binary and --data-dir must be absolute paths, got %q and %q", name, unit.Bin, unit.DataDir)
	}
	if unit.HookBin == "" {
		unit.HookBin = besideBin(unit.Bin, "hook")
	}
	if unit.GitHubBin == "" {
		unit.GitHubBin = besideBin(unit.Bin, "github")
	}
	return unit, nil
}

// defaultImages sets the images a hub run as arg0 runs when its command
// line names none, before settleDefaultImages looks on the host.
func (unit *hubUnit) defaultImages(arg0 string) {
	unit.runAs = nameOf(arg0)
	unit.WorkstationImage, unit.EgressImage = workstationImageFor(unit.runAs), egressImageFor(unit.runAs)
}

// settleDefaultImages picks each image the hub's command line doesn't name
// as the hub picks it at its start (defaultImage), looking on this host, so
// the upgrade keeps, tags and rolls back the images the hub runs.
func (up *upgrader) settleDefaultImages(ctx context.Context, unit *hubUnit) {
	if unit.runAs == "" {
		return
	}
	onHost := func(image string) bool {
		_, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"image", "inspect", "--format", "{{.Id}}", image}})
		return err == nil
	}
	other := otherName(unit.runAs)
	if !unit.workstationNamed {
		unit.WorkstationImage = defaultImage(workstationImageFor(unit.runAs), workstationImageFor(other), onHost)
	}
	if !unit.egressNamed {
		unit.EgressImage = defaultImage(egressImageFor(unit.runAs), egressImageFor(other), onHost)
	}
}

// makeImage is the make line that builds the images a source upgrade
// installs, under the name of the images the hub runs. A checkout from
// before the rename ignores IMAGE_NAME and builds spool-*, and so does
// every checkout for a hub whose image is a name of the operator's.
func (unit hubUnit) makeImage() string {
	for _, name := range []string{newName, oldName} {
		if unit.WorkstationImage == workstationImageFor(name) {
			return "make image IMAGE_NAME=" + name
		}
	}
	return "make image"
}

// readFlags sets the paths and names the hub's command line gives, argv[0]
// being the binary: a unit's ExecStart, or the command line a manual hub
// runs with (#1311).
func (unit *hubUnit) readFlags(argv []string) error {
	flags := map[string]*string{
		"data-dir": &unit.DataDir, "hook-bin": &unit.HookBin, "github-bin": &unit.GitHubBin, "listen": &unit.Listen,
		"workstation-image": &unit.WorkstationImage, "egress-image": &unit.EgressImage,
	}
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		flagName, value, inline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		target, known := flags[flagName]
		if !known {
			continue
		}
		if !inline {
			if i+1 >= len(argv) {
				return fmt.Errorf("%s has no value", arg)
			}
			i++
			value = argv[i]
		}
		*target = value
		switch flagName {
		case "workstation-image":
			unit.workstationNamed = true
		case "egress-image":
			unit.egressNamed = true
		}
	}
	return nil
}

// parseExecStart reads one ExecStart value: `{ path=/x ; argv[]=/x a b ;
// ignore_errors=no ; … }`. argv is split on spaces, which is how systemctl
// prints it; a path with a space in it isn't a layout the hub supports.
func parseExecStart(value string) (string, []string, error) {
	value = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(value), "{"), "}")
	var path string
	var argv []string
	for field := range strings.SplitSeq(value, " ; ") {
		key, rest, _ := strings.Cut(strings.TrimSpace(field), "=")
		switch key {
		case "path":
			path = rest
		case "argv[]":
			argv = strings.Fields(rest)
		}
	}
	if path == "" || len(argv) == 0 {
		return "", nil, errors.New("ExecStart has no path= or argv[]=")
	}
	return path, argv, nil
}

// installed is every file an upgrade installs, the hub binary first: the
// others may be missing from a layout older than them.
func (unit hubUnit) installed() []string { return []string{unit.Bin, unit.HookBin, unit.GitHubBin} }

// defaultUnit is the unit --unit names when it is left out: rulo when a
// rulo unit is installed, and otherwise spool, the unit a hub installed
// before the rename keeps (ADR-0074; until 1.1).
func (up *upgrader) defaultUnit(ctx context.Context) string {
	show, err := up.host.Run(ctx, hostCmd{Name: "systemctl", Args: []string{"show", newName, "-p", "ExecStart"}})
	if err != nil {
		return oldName
	}
	for line := range strings.SplitSeq(show, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok && key == "ExecStart" && value != "" {
			return newName
		}
	}
	return oldName
}
