package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/enes-alatas/rulo/internal/datadir"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
)

// `rulo upgrade` (ADR-0057): one root-run command that upgrades the hub a
// systemd unit runs, backs it up first, and rolls it back when the new hub
// doesn't come up healthy at the version it was meant to be. Only the
// operator runs it: no route, button, tool or timer reaches it.

// releaseTag is a tag `rulo upgrade` takes as a target. It is checked
// before it goes into a URL, a path or a git command.
var releaseTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)

// imageRef is what a candidate's `rulo images` must name: a reference by
// digest, nothing else (ADR-0057).
var imageRef = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[0-9a-f]{64}$`)

// attestedRepos are the repository names a release's attestation may be
// signed with: the name before the rename and the one after (ADR-0074;
// until 1.1).
var attestedRepos = []string{upgradeRepo, "enes-alatas/rulo"}

const (
	upgradeRepo        = "enes-alatas/spool"
	defaultBackupDir   = "/var/backups/rulo"
	defaultBackupPath  = "/usr/local/sbin/rulo-backup.sh"
	defaultRestorePath = "/usr/local/sbin/rulo-restore.sh"
	// the same three before the rename: a backup directory that only exists
	// under its old name is used, so retention sees one history, and the
	// scripts' old paths are kept as links, because an operator's timer
	// names them (ADR-0074)
	// until 1.1 (ADR-0074)
	legacyBackupDir   = "/var/backups/spool"
	legacyBackupPath  = "/usr/local/sbin/spool-backup.sh"
	legacyRestorePath = "/usr/local/sbin/spool-restore.sh"
	// maxArchive bounds a release download; a release archive is a few
	// tens of MiB.
	maxArchive = 256 << 20
)

// hostCmd is one command the upgrade runs on the host. User "" is root,
// with root's environment; any other user gets an empty one but for Env,
// so nothing of root's reaches it. Login runs Args[0] through that user's
// login shell instead, which is how a build finds the owner's Go and Node.
type hostCmd struct {
	User  string
	Login bool
	Env   []string
	Name  string
	Args  []string
}

// String is the command as run: under cmd.User's name when it runs as
// another user, bare when it runs as the upgrade's own (root under a unit,
// the hub's user with --no-unit, #1311).
func (cmd hostCmd) String() string {
	line := strings.Join(append([]string{cmd.Name}, cmd.Args...), " ")
	if cmd.User == "" {
		return line
	}
	return cmd.User + ": " + line
}

// upgradeHost is every command the upgrade runs, behind one call, so the
// order it runs them in is what its tests read.
type upgradeHost interface {
	Run(ctx context.Context, cmd hostCmd) (string, error)
}

// execHost runs commands for real. Another user's command goes through
// runuser, with `env -i` so it starts from an empty environment.
type execHost struct{}

func (execHost) Run(ctx context.Context, cmd hostCmd) (string, error) {
	var c *exec.Cmd
	switch {
	case cmd.User == "" && cmd.Login:
		// a script, as the user the upgrade runs as (#1311)
		c = exec.CommandContext(ctx, "sh", "-c", cmd.Name)
	case cmd.User == "":
		c = exec.CommandContext(ctx, cmd.Name, cmd.Args...)
	case cmd.Login:
		c = exec.CommandContext(ctx, "runuser", "-l", cmd.User, "-c", cmd.Name)
	default:
		args := append([]string{"-u", cmd.User, "--", "env", "-i"}, cmd.Env...)
		c = exec.CommandContext(ctx, "runuser", append(append(args, cmd.Name), cmd.Args...)...)
	}
	var stderr strings.Builder
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		if said := strings.TrimSpace(stderr.String()); said != "" {
			err = fmt.Errorf("%w: %s", err, said)
		}
		return string(out), fmt.Errorf("%s: %w", cmd, err)
	}
	return string(out), nil
}

// upgrader holds what one run reads and the knobs its tests turn.
type upgrader struct {
	host    upgradeHost
	http    *http.Client
	out     io.Writer
	euid    func() int
	getenv  func(string) string
	lookGh  func() (string, error)
	freeAt  func(dir string) (uint64, error)
	ownerOf func(path string) (*user.User, error)
	// lookupUser finds the unit's User=, who runs the scripts (#1583)
	lookupUser func(name string) (*user.User, error)
	// for a hub with no unit (#1311)
	uidOf    func(path string) (int, error)
	selfExe  func() (string, error)
	exeOf    func(ctx context.Context, pid int) (string, error)
	argvOf   func(ctx context.Context, pid int) ([]string, error)
	procDir  string // /proc, where Linux gives a process's argv
	lookPath func(name string) (string, error)
	goos     string
	stopWait time.Duration
	// startWait is how long a manual hub's operator has to start it
	startWait time.Duration
	// attention colours the manual start's prompt and keeps it blinking
	// while the upgrade waits: set when the output is a terminal that
	// takes colour (#1311)
	attention bool

	releaseBase string // https://github.com/<repo>/releases
	apiBase     string // https://api.github.com
	platform    string // linux_amd64
	backupDir   string
	backupPath  string
	restorePath string
	// the backup directory and script paths from before the rename, each
	// "" for none (ADR-0074)
	legacyBackupDir, legacyBackupPath, legacyRestorePath string
	// scriptsKept are the script paths this run replaced, each with its
	// *.previous beside it, which a rollback puts back (#1583)
	scriptsKept []string
	healthWait  time.Duration
	healthEvery time.Duration
	// began is when the run started, for the time each step reports
	began time.Time

	// set by the flags
	unitName           string
	target             string
	fromSource         string
	requireAttestation bool
	dryRun             bool
	noUnit             bool
	dataDir            string // a manual hub's
	listen             string // a manual hub's, when it isn't running
	backupDirSet       bool
}

func newUpgrader(out io.Writer) *upgrader {
	up := &upgrader{
		host:   execHost{},
		http:   &http.Client{Timeout: 10 * time.Minute, CheckRedirect: httpsOnly},
		out:    out,
		euid:   os.Geteuid,
		getenv: os.Getenv,
		lookGh: func() (string, error) { return exec.LookPath("gh") },
		freeAt: freeBytes,
		ownerOf: func(path string) (*user.User, error) {
			uid, err := fileOwner(path)
			if err != nil {
				return nil, err
			}
			return user.LookupId(strconv.Itoa(uid))
		},
		lookupUser:  user.Lookup,
		releaseBase: "https://github.com/" + upgradeRepo + "/releases",
		apiBase:     "https://api.github.com",
		platform:    goPlatform(),
		backupDir:   defaultBackupDir,
		backupPath:  defaultBackupPath,
		restorePath: defaultRestorePath,

		legacyBackupDir:   legacyBackupDir,
		legacyBackupPath:  legacyBackupPath,
		legacyRestorePath: legacyRestorePath,
		healthWait:        2 * time.Minute,
		healthEvery:       2 * time.Second,
		uidOf:             fileOwner,
		selfExe: func() (string, error) {
			self, err := os.Executable()
			if err != nil {
				return "", err
			}
			return filepath.EvalSymlinks(self)
		},
		lookPath:  exec.LookPath,
		goos:      goruntime.GOOS,
		procDir:   "/proc",
		stopWait:  manualStopWait,
		startWait: 10 * time.Minute,
		dataDir:   defaultDataDir(),
		listen:    "127.0.0.1:8080",
	}
	up.exeOf = up.exeOfDefault
	up.argvOf = up.argvOfDefault
	return up
}

// httpsOnly follows a release download's redirect only to another HTTPS
// address: the bytes are checked by their sum, but nothing goes in clear.
func httpsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing a redirect to %s: not https", req.URL.Redacted())
	}
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	return nil
}

func upgradeCommand(args []string, stdout, stderr io.Writer) int {
	up := newUpgrader(stdout)
	up.attention = colourTerminal(stdout)
	fs := flag.NewFlagSet(runName()+" upgrade", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&up.unitName, "unit", "", "the systemd unit that runs the hub (default rulo, or spool when only it is installed)")
	fs.StringVar(&up.fromSource, "from-source", "", "build the target in this checkout, as its owner, rather than download a release")
	fs.BoolVar(&up.requireAttestation, "require-attestation", false, "refuse a release whose attestation can't be checked with gh")
	fs.BoolVar(&up.dryRun, "dry-run", false, "print the plan with the unit's paths and change nothing")
	fs.StringVar(&up.backupDir, "backup-dir", defaultBackupDir, "where the backup taken before the start goes, or /var/backups/spool while only that exists (with --no-unit: rulo-backups beside the data directory, or spool-backups while only that exists)")
	fs.BoolVar(&up.noUnit, "no-unit", false, "upgrade a hub no systemd unit runs, started by hand; implied where there is no systemctl")
	fs.StringVar(&up.dataDir, "data-dir", up.dataDir, "with --no-unit: the hub's data directory")
	fs.StringVar(&up.listen, "listen", up.listen, "with --no-unit: the hub's address, when it isn't running to say")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: sudo %[1]s upgrade [vX.Y.Z | main] [flags]\n       %[1]s upgrade --no-unit [--data-dir DIR] [vX.Y.Z | main] [flags]\n\nUpgrades the hub the unit runs, or with --no-unit one started by hand: no target is the latest release (ADR-0057).\n", runName())
		fs.PrintDefaults()
	}
	// the target may come before the flags or after them
	var positional []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(positional) > 1 {
		fmt.Fprintf(stderr, "%s upgrade: one target at most, got %q\n", runName(), positional)
		return 2
	}
	if len(positional) == 1 {
		up.target = positional[0]
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if !up.noUnit {
		if _, err := up.lookPath("systemctl"); err != nil {
			up.noUnit = true
		}
	}
	if up.noUnit && set["unit"] {
		fmt.Fprintln(stderr, runName()+" upgrade: --unit names a systemd unit, and --no-unit has none")
		return 2
	}
	if !up.noUnit && (set["data-dir"] || set["listen"]) {
		fmt.Fprintln(stderr, runName()+" upgrade: --data-dir and --listen are for --no-unit; a unit's own are read from it")
		return 2
	}
	up.backupDirSet = set["backup-dir"]
	if err := up.run(context.Background()); err != nil {
		fmt.Fprintf(stderr, "%s upgrade: %v\n", runName(), err)
		return 1
	}
	return 0
}

// plan is what a run resolved before anything changed.
type plan struct {
	unit      hubUnit
	tag       string // the release or tag, "" for main
	checkout  string // the checkout a source build runs in, "" for a release
	home      string // the checkout the unit runs its binary from, if any
	homeOwner *user.User
	// buildIsInstall: the unit runs the build checkout's own bin/spool,
	// so make build is the install (ADR-0057)
	buildIsInstall bool
	owner          *user.User
	// noDocker: a hub with no unit whose user reaches no docker, so the
	// upgrade keeps, pulls and tags no image (#1311)
	noDocker bool
	// langfuse is the operator's Langfuse env file move, nil for none (#1829)
	langfuse *langfuseMove
	// leftovers is what moved loops left behind, nil when not looked (#1831)
	leftovers *legacyLeftovers
}

func (up *upgrader) printf(format string, args ...any) {
	fmt.Fprintf(up.out, format+"\n", args...)
}

// step says what the upgrade starts on now, with the time since it began,
// so a long build or backup reads as work going on rather than a hang
// (#947).
func (up *upgrader) step(format string, args ...any) {
	elapsed := time.Duration(0)
	if !up.began.IsZero() {
		elapsed = time.Since(up.began).Round(time.Second)
	}
	up.printf("%s upgrade [%s]: "+format, append([]any{runName(), elapsed}, args...)...)
}

func (up *upgrader) run(ctx context.Context) error {
	up.began = time.Now()
	if up.euid() != 0 && !up.dryRun && !up.noUnit {
		return fmt.Errorf("run it as root (sudo %s upgrade): it stops the unit, installs the binary and runs the backup", runName())
	}
	p, err := up.resolve(ctx)
	if err != nil {
		return err
	}
	if p.unit.Manual && !up.dryRun {
		if err := up.checkManualUser(p.unit); err != nil {
			return err
		}
	}
	// a source build needs its tools as the owner's login shell finds
	// them, which is checked before the plan is shown or anything moves
	if up.sourceBuild() && (up.euid() == 0 || up.asSelf()) {
		if err := up.checkBuildTools(ctx, p); err != nil {
			return err
		}
	}
	if up.dryRun {
		if !p.noDocker {
			p.langfuse = up.findLangfuse(ctx, p.unit)
			p.leftovers = up.findLegacyLeftovers(ctx, p.unit)
		}
		up.printPlan(p)
		if up.sourceBuild() && up.euid() != 0 && !up.asSelf() {
			up.printf("  (the build tools are checked as %s only under sudo)", p.owner.Username)
		}
		return nil
	}
	return up.execute(ctx, p)
}

// resolve reads the unit and the target, and checks they fit together.
// It changes nothing.
func (up *upgrader) resolve(ctx context.Context) (plan, error) {
	var unit hubUnit
	if up.noUnit {
		var err error
		if unit, err = up.resolveManual(ctx); err != nil {
			return plan{}, err
		}
		if !up.backupDirSet {
			up.backupDir = filepath.Join(filepath.Dir(unit.DataDir), "rulo-backups")
			// until 1.1 (ADR-0074)
			up.legacyBackupDir = filepath.Join(filepath.Dir(unit.DataDir), "spool-backups")
		}
	} else {
		if up.unitName == "" {
			up.unitName = up.defaultUnit(ctx)
		}
		show, err := up.host.Run(ctx, hostCmd{Name: "systemctl", Args: []string{"show", up.unitName, "-p", "ExecStart", "-p", "User"}})
		if err != nil {
			return plan{}, err
		}
		if unit, err = parseUnit(up.unitName, show); err != nil {
			return plan{}, err
		}
	}
	// a backup directory there only under its old name is the one used,
	// so the backups before the rename and after it are one history
	// until 1.1 (ADR-0074)
	if !up.backupDirSet && up.legacyBackupDir != "" && !isDir(up.backupDir) && isDir(up.legacyBackupDir) {
		up.backupDir = up.legacyBackupDir
	}
	// the hub's own user installs no scripts whatever the target, so the
	// pair it backs up through is settled here, before the plan names it
	if up.asSelf() {
		up.installedScripts()
	}
	p := plan{unit: unit}
	var err error
	// a hub with no unit may run no docker at all, such as one of bare
	// loops on a Mac: the image steps are then left out, and said so
	if unit.Manual {
		if _, err := up.lookPath("docker"); err != nil {
			p.noDocker = true
		} else if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"info", "--format", "{{.ID}}"}}); err != nil {
			p.noDocker = true
		}
	}
	// the backup script refuses an --out inside the data directory, and it
	// runs only after the stop: refuse it here, before anything moves (#1085)
	if inside, err := within(up.backupDir, unit.DataDir); err != nil {
		return plan{}, err
	} else if inside {
		return plan{}, fmt.Errorf("--backup-dir %s is inside the data directory %s, which the backup refuses: name a directory outside it, or leave the flag out for %s", up.backupDir, unit.DataDir, defaultBackupDir)
	}
	switch {
	case up.target == "main":
	case up.target == "" && up.fromSource != "":
		return plan{}, errors.New("--from-source builds a tag or main: name it")
	case up.target == "":
	case releaseTag.MatchString(up.target):
		p.tag = up.target
	default:
		return plan{}, fmt.Errorf("target %q is neither vX.Y.Z nor main", up.target)
	}
	if up.sourceBuild() {
		p.checkout = up.fromSource
		if p.checkout == "" {
			p.checkout = checkoutOf(unit.Bin)
		}
		if p.checkout == "" {
			return plan{}, fmt.Errorf("%s isn't in a checkout: name the one to build main in with --from-source", unit.Bin)
		}
		if p.checkout, err = filepath.Abs(p.checkout); err != nil {
			return plan{}, err
		}
		if _, err := os.Stat(filepath.Join(p.checkout, ".git")); err != nil {
			return plan{}, fmt.Errorf("%s is not a git checkout", p.checkout)
		}
	}
	if home := checkoutOf(unit.Bin); home != "" {
		p.home = home
		if p.homeOwner, err = up.ownerOf(home); err != nil {
			return plan{}, fmt.Errorf("the owner of %s: %w", home, err)
		}
		p.buildIsInstall = p.checkout == home && sameFile(unit.Bin, filepath.Join(home, "bin", checkoutBuild(home)))
	}
	if p.checkout != "" {
		if p.owner, err = up.ownerOf(p.checkout); err != nil {
			return plan{}, fmt.Errorf("the owner of %s: %w", p.checkout, err)
		}
	}
	// last, once nothing is left to refuse: the images the hub runs, read
	// off the host as the hub reads them at its start
	if !p.noDocker {
		up.settleDefaultImages(ctx, &p.unit)
	}
	return p, nil
}

// checkoutOf is the checkout a binary at <checkout>/bin/spool sits in, ""
// when it sits anywhere else.
func checkoutOf(bin string) string {
	dir := filepath.Dir(bin)
	if filepath.Base(dir) != "bin" {
		return ""
	}
	checkout := filepath.Dir(dir)
	if _, err := os.Stat(filepath.Join(checkout, ".git")); err != nil {
		return ""
	}
	return checkout
}

func sameFile(a, b string) bool {
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

func (up *upgrader) printPlan(p plan) {
	u := p.unit
	target := p.tag
	switch {
	case up.target == "main":
		target = "main"
	case target == "":
		target = "the latest release"
	}
	if u.Manual {
		running := "not running"
		if len(u.Start) > 0 {
			running = "running: " + u.startCommand()
		}
		up.printf("%s upgrade: plan for the hub with no unit on %s (dry run; nothing changes)", runName(), u.DataDir)
		up.printf("  hub         %s", running)
	} else {
		up.printf("%s upgrade: plan for unit %s (dry run; nothing changes)", runName(), u.Name)
	}
	up.printf("  binary      %s  (hook %s, github helper %s)", u.Bin, u.HookBin, u.GitHubBin)
	up.printf("  data        %s", u.DataDir)
	up.printf("  health      http://%s/api/health", healthHost(u.Listen))
	if p.noDocker {
		up.printf("  images      none: this user reaches no docker, so no image is kept, pulled or tagged")
	} else {
		up.printf("  images      %s, %s", u.WorkstationImage, u.EgressImage)
	}
	up.printf("  target      %s", target)
	var steps []string
	if !p.noDocker {
		steps = append(steps, "tag the images "+u.WorkstationImage+" and "+u.EgressImage+" point at as "+previousImage(u.WorkstationImage)+" and "+previousImage(u.EgressImage)+", for a rollback")
	}
	if up.sourceBuild() {
		steps = append(steps, fmt.Sprintf("in %s, as %s: git fetch, check out %s, make build, %s", p.checkout, p.owner.Username, target, u.makeImage()))
	} else {
		pull := "; pull the images by digest"
		if p.noDocker {
			pull = ""
		}
		steps = append(steps, "download the "+up.platform+" archive and SHA256SUMS, check the sum and, with gh, the attestation"+pull)
	}
	asker, wait := "nobody", up.healthWait
	if up.asSelf() {
		asker = "you"
	}
	if u.Manual {
		wait = up.startWait
	}
	scriptsCheck := "check " + up.backupPath + " and " + up.restorePath + " are installed and " + up.backupDir + " has room"
	if !up.asSelf() {
		scriptsCheck = "check " + up.backupDir + " has room and, for a target that carries no scripts, that " + up.backupPath + " and " + up.restorePath + " are installed"
		if up.legacyBackupPath != "" {
			scriptsCheck += ", or " + up.legacyBackupPath + " and " + up.legacyRestorePath + " when only those are, which it then backs up through"
		}
	}
	steps = append(steps,
		"ask the new build, as "+asker+", for its version, migrations and images; refuse a data directory holding both "+datadir.DBName+" and the pre-rename database, and a downgrade onto "+datadir.DBPath(u.DataDir),
		scriptsCheck,
		u.stopWhat(),
	)
	if !up.asSelf() {
		links := ""
		if up.legacyBackupPath != "" {
			links = ", and turn " + up.legacyBackupPath + " and " + up.legacyRestorePath + ", those there are, into links to them"
		}
		steps = append(steps, "install the target's backup and restore scripts as "+up.backupPath+" and "+up.restorePath+", keeping those there as *.previous"+links+"; a target from before #1583 carries none, and those installed are used")
	}
	steps = append(steps,
		up.backupPath+" --data-dir "+u.DataDir+" --out "+up.backupDir+" --no-volumes (the upgrade changes no workstation volume)"+up.scriptsAs(u),
		"keep "+u.Bin+", "+u.HookBin+" and "+u.GitHubBin+" as *.previous, those there are",
		"install the new build there"+map[bool]string{true: " (the build is the install: " + map[bool]string{true: "the hub", false: "the unit"}[u.Manual] + " runs the checkout's bin/" + checkoutBuild(p.checkout) + ")", false: ""}[p.buildIsInstall],
		u.startWhat(),
		"wait up to "+wait.String()+" for /api/health and /api/version at the target; else roll back the binary, the images and the data directory",
	)
	if line := p.langfuse.planLine(); line != "" {
		steps = append(steps, line)
	}
	steps = append(steps, p.leftovers.planLines()...)
	for i, step := range steps {
		up.printf("  %d. %s", i+1, step)
	}
}

// candidate is the new build, checked before anything stops.
type candidate struct {
	spool, hook string // files to install
	// github is spool-github, "" for a build from before it (#1054): the
	// hub runs without it, and says so.
	github  string
	version string   // what /api/version must answer
	pulls   []string // for a release: refs by digest, workstation then egress
	// backup and restore are the target's own backup and restore
	// scripts, which the upgrade installs before it backs up;
	// both "" for a target that carries none, whose installed pair must
	// already be there (#1583)
	backup, restore string
	cleanup         func()
}

// scripts are the files a candidate installs as the backup and restore
// scripts, each then the path it goes to, nil when it carries none or
// the upgrade runs as the hub's own user, who can't write them (#1583).
func (up *upgrader) scripts(cand candidate) [][2]string {
	if cand.backup == "" || cand.restore == "" || up.asSelf() {
		return nil
	}
	return [][2]string{{cand.backup, up.backupPath}, {cand.restore, up.restorePath}}
}

// execute runs the runbook's order (ADR-0057). Every check comes before the stop,
// and a failure after the start rolls back.
func (up *upgrader) execute(ctx context.Context, p plan) error {
	u := p.unit
	// 1. the images, before any build or pull moves them: each gets a
	// second name of its own, which the rollback retags from. A name, not
	// the bare id: a build that moves a tag can drop the image it left
	// behind, as one did on an operator's host, and the id with it (#1086).
	recorded := map[string]string{}
	images := []string{u.WorkstationImage, u.EgressImage}
	if p.noDocker {
		up.step("this user reaches no docker: no image is kept, pulled or tagged")
		images = nil
	}
	for _, name := range images {
		id, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"image", "inspect", "--format", "{{.Id}}", name}})
		if err != nil {
			continue
		}
		previous := previousImage(name)
		if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"tag", strings.TrimSpace(id), previous}}); err != nil {
			return fmt.Errorf("nothing changed: keeping %s as %s for a rollback: %w", name, previous, err)
		}
		recorded[name] = previous
	}
	retag := func() []error {
		var errs []error
		for _, name := range []string{u.WorkstationImage, u.EgressImage} {
			if previous := recorded[name]; previous != "" {
				if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"tag", previous, name}}); err != nil {
					errs = append(errs, err)
				}
			}
		}
		return errs
	}

	// in place, the build overwrites the running binary: keep it first
	if p.buildIsInstall {
		if err := up.keepPrevious(p); err != nil {
			return err
		}
	}
	// 2. the build, checked
	cand, err := up.obtain(ctx, p)
	if cand.cleanup != nil {
		defer cand.cleanup()
	}
	if p.noDocker {
		cand.pulls = nil
	}
	if err == nil {
		// a target that carries no scripts backs up through those
		// installed, which may be the old-named pair (ADR-0074)
		if up.scripts(cand) == nil {
			up.installedScripts()
		}
		err = up.check(ctx, p, cand)
	}
	if err != nil {
		if up.sourceBuild() {
			// make image already moved the names: put them back
			retag()
		}
		if p.buildIsInstall {
			// make build already replaced the unit's binary: a refused
			// build must not be what the next restart starts
			if restoreErr := up.restorePrevious(p); restoreErr != nil {
				return errors.Join(err, fmt.Errorf("putting back %s.previous: %w", p.unit.Bin, restoreErr))
			}
		}
		return err
	}

	// 3. stop
	up.step("stopping %s", u.label())
	if err := up.stopHub(ctx, u); err != nil {
		return err
	}
	// the target's backup and restore scripts, so the backup below and any
	// restore of it run the build that will read it (#1583)
	if scripts := up.scripts(cand); scripts != nil {
		up.step("installing the target's scripts as %s and %s", up.backupPath, up.restorePath)
		if err := up.installScripts(scripts); err != nil {
			return up.unstarted(ctx, p, retag, false, fmt.Errorf("installing the target's backup and restore scripts: %w", err))
		}
	}
	// 4. back up the data directory alone: the upgrade changes no
	// workstation volume, and its rollback leaves them as they are, so
	// copying them would only keep the hub down longer (#947)
	up.step("backing up %s into %s (the workstation volumes stay as they are)", u.DataDir, up.backupDir)
	dataFile, keysFile, err := up.backUp(ctx, u)
	if err != nil {
		return up.unstarted(ctx, p, retag, false, fmt.Errorf("the backup failed, so nothing was installed: %w", err))
	}
	up.step("backup %s%s", dataFile, map[bool]string{true: ", keys " + keysFile, false: ""}[keysFile != ""])
	// 5, 6. keep the previous pair, install the new one, tag the images
	if !p.buildIsInstall {
		if err := up.keepPrevious(p); err != nil {
			return up.unstarted(ctx, p, retag, true, err)
		}
		installs := map[string]string{cand.spool: u.Bin, cand.hook: u.HookBin}
		if cand.github != "" {
			installs[cand.github] = u.GitHubBin
		}
		for src, dst := range installs {
			if err := installFile(src, dst, p.ownerIfInCheckout(dst)); err != nil {
				return up.unstarted(ctx, p, retag, true, err)
			}
		}
	}
	for i, ref := range cand.pulls {
		name := []string{u.WorkstationImage, u.EgressImage}[i]
		if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"tag", ref, name}}); err != nil {
			return up.unstarted(ctx, p, retag, true, err)
		}
	}
	// 7, 8. start, and check
	up.step("starting %s on %s", u.label(), cand.version)
	err = up.startHub(ctx, u)
	if err == nil {
		wait := up.healthWait
		if u.Manual {
			wait = up.startWait
		}
		up.step("waiting up to %s for %s to answer at %s", wait, u.label(), cand.version)
		err = up.healthy(ctx, u, cand.version, wait)
	}
	if err == nil {
		up.step("%s runs %s and answers healthy. The backup is %s; the previous build is %s.previous.", u.label(), cand.version, dataFile, u.Bin)
		if !p.noDocker {
			up.moveLangfuse(ctx, u)
			up.removeLegacyLeftovers(ctx, u)
		}
		return nil
	}
	up.step("the new hub failed its check (%v); rolling back", err)
	return up.rollback(ctx, p, dataFile, keysFile, retag, err)
}

// unstarted puts the previous build back when the new one never started:
// the database wasn't migrated, so the binary and the images are enough.
// installed says the new pair may be in place already; a build that is
// the install always is.
func (up *upgrader) unstarted(ctx context.Context, p plan, retag func() []error, installed bool, cause error) error {
	up.step("%v; putting the previous build back", cause)
	var steps []rollbackStep
	if installed || p.buildIsInstall {
		steps = append(steps, rollbackStep{"put back " + p.unit.Bin + ".previous", func() error { return up.restorePrevious(p) }})
	}
	steps = append(steps, up.scriptsBack()...)
	steps = append(steps, []rollbackStep{
		{p.unit.retagPrevious(), func() error { return errors.Join(retag()...) }},
		{p.unit.startWhat(), func() error { return up.startHub(ctx, p.unit) }},
	}...)
	if err := up.runSteps(steps); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

type rollbackStep struct {
	what string
	do   func() error
}

// runSteps runs a rollback in order. A step that fails stops it, with the
// steps left printed for the operator: it never retries blindly.
func (up *upgrader) runSteps(steps []rollbackStep) error {
	for i, step := range steps {
		up.step("rollback: %s", step.what)
		if err := step.do(); err != nil {
			up.step("rollback stopped at %q: %v", step.what, err)
			up.printf("%s upgrade: left to do by hand, in order (%s):", runName(), docsRollingBack)
			for _, left := range steps[i:] {
				up.printf("  - %s", left.what)
			}
			return fmt.Errorf("the rollback stopped at %q: %w", step.what, err)
		}
	}
	return nil
}

// rollback undoes a failed upgrade (ADR-0057): the binary, the images and the data
// directory go back; the volumes stay as they are.
func (up *upgrader) rollback(ctx context.Context, p plan, dataFile, keysFile string, retag func() []error, cause error) error {
	u := p.unit
	failed := u.DataDir + ".failed-upgrade"
	if _, err := os.Lstat(failed); err == nil {
		failed += "." + time.Now().UTC().Format("20060102T150405Z")
	}
	restore := []string{"--data", dataFile, "--data-dir", u.DataDir, "--no-volumes"}
	if keysFile != "" {
		restore = append(restore, "--keys", keysFile)
	}
	steps := []rollbackStep{
		{u.stopWhat(), func() error { return up.stopHub(ctx, u) }},
		{"move " + u.DataDir + " aside as " + failed, func() error { return os.Rename(u.DataDir, failed) }},
		{up.restorePath + " " + strings.Join(restore, " "), func() error {
			return up.restore(ctx, u, restore, slices.DeleteFunc([]string{dataFile, keysFile}, func(file string) bool { return file == "" })...)
		}},
		{u.retagPrevious(), func() error { return errors.Join(retag()...) }},
		{"put back " + u.Bin + ".previous, " + u.HookBin + ".previous and " + u.GitHubBin + ".previous, those there are", func() error { return up.restorePrevious(p) }},
	}
	// the restore above ran the target's own script, on its own backup;
	// the previous scripts go back with the previous build (#1583)
	steps = append(steps, up.scriptsBack()...)
	steps = append(steps, rollbackStep{u.startWhat(), func() error { return up.startHub(ctx, u) }})
	if err := up.runSteps(steps); err != nil {
		return errors.Join(cause, err)
	}
	up.step("rolled back. The failed upgrade's data directory is %s (it holds the hub's credentials: delete it once the hub is checked); the backup is %s.", failed, dataFile)
	return fmt.Errorf("the upgrade failed and was rolled back: %w", cause)
}

// ownerIfInCheckout is who a file at path belongs to: the owner of the
// checkout the unit runs from, for a file in it, so root leaves no file of
// its own there; nil, root, anywhere else.
func (p plan) ownerIfInCheckout(path string) *user.User {
	if p.home != "" && strings.HasPrefix(path, p.home+string(filepath.Separator)) {
		return p.homeOwner
	}
	return nil
}

// installScripts installs each script over its path, root's, mode 0755,
// keeping the one there as *.previous first. A path with no script yet
// gets one, and a rollback leaves it: the hub needs it either way.
func (up *upgrader) installScripts(scripts [][2]string) error {
	for _, script := range scripts {
		src, dst := script[0], script[1]
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if _, err := os.Stat(dst); err == nil {
			if err := installFile(dst, dst+".previous", nil); err != nil {
				return fmt.Errorf("keeping %s: %w", dst, err)
			}
			up.scriptsKept = append(up.scriptsKept, dst)
		}
		if err := installFile(src, dst, nil); err != nil {
			return err
		}
	}
	return up.linkLegacyScripts()
}

// linkLegacyScripts turns each script path from before the rename that is
// there into a link to its new path, keeping what it was as *.previous for
// a rollback, which puts it back as it was. An operator's timer names the
// old path (ADR-0074); run through it, the script still names its files
// the old way. A path that isn't there gets no link: a hub installed since
// the rename has no timer naming it.
// until 1.1 (ADR-0074)
func (up *upgrader) linkLegacyScripts() error {
	for old, target := range map[string]string{up.legacyBackupPath: up.backupPath, up.legacyRestorePath: up.restorePath} {
		if old == "" || old == target {
			continue
		}
		if _, err := os.Lstat(old); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if to, err := os.Readlink(old); err == nil && to == target {
			continue
		}
		if err := installFile(old, old+".previous", nil); err != nil {
			return fmt.Errorf("keeping %s: %w", old, err)
		}
		up.scriptsKept = append(up.scriptsKept, old)
		// a link made beside it and renamed over it, so the path never
		// goes missing for a timer that fires in between
		scratch := filepath.Join(filepath.Dir(old), "."+filepath.Base(old)+".link")
		_ = os.Remove(scratch)
		if err := os.Symlink(target, scratch); err != nil {
			return err
		}
		if err := os.Rename(scratch, old); err != nil {
			_ = os.Remove(scratch)
			return err
		}
	}
	return nil
}

// installedScripts makes the backup and restore paths the pair a target
// that carries no scripts backs up through: the new ones, or the old ones
// when only those are installed, as on a hub a v0.9 upgrade brought here.
// until 1.1 (ADR-0074)
func (up *upgrader) installedScripts() {
	if up.legacyBackupPath == "" {
		return
	}
	if _, err := os.Stat(up.backupPath); err == nil {
		return
	}
	if _, err := os.Stat(up.legacyBackupPath); err == nil {
		up.backupPath, up.restorePath = up.legacyBackupPath, up.legacyRestorePath
	}
}

// restoreScripts puts back the scripts installScripts replaced.
func (up *upgrader) restoreScripts() error {
	for _, path := range up.scriptsKept {
		if err := installFile(path+".previous", path, nil); err != nil {
			return err
		}
	}
	return nil
}

// scriptsBack is the rollback step that puts the previous scripts back,
// none when this run replaced none.
func (up *upgrader) scriptsBack() []rollbackStep {
	if len(up.scriptsKept) == 0 {
		return nil
	}
	return []rollbackStep{{"put back " + strings.Join(up.scriptsKept, ".previous and ") + ".previous", up.restoreScripts}}
}

func (up *upgrader) keepPrevious(p plan) error {
	for _, path := range p.unit.installed() {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) && path != p.unit.Bin {
			continue
		}
		if err := installFile(path, path+".previous", p.ownerIfInCheckout(path)); err != nil {
			return fmt.Errorf("keeping %s: %w", path, err)
		}
	}
	return nil
}

func (up *upgrader) restorePrevious(p plan) error {
	for _, path := range p.unit.installed() {
		if _, err := os.Stat(path + ".previous"); errors.Is(err, os.ErrNotExist) && path != p.unit.Bin {
			continue
		}
		if err := installFile(path+".previous", path, p.ownerIfInCheckout(path)); err != nil {
			return err
		}
	}
	return nil
}

// installFile copies src over dst, mode 0755, through a file beside dst
// renamed into place, so the unit never starts half a binary. owner nil
// leaves it root's.
func installFile(src, dst string, owner *user.User) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	scratch, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(scratch.Name()) }()
	if _, err := io.Copy(scratch, in); err != nil {
		scratch.Close()
		return err
	}
	if err := scratch.Chmod(0o755); err != nil {
		scratch.Close()
		return err
	}
	if owner != nil {
		uid, _ := strconv.Atoi(owner.Uid)
		gid, _ := strconv.Atoi(owner.Gid)
		if err := scratch.Chown(uid, gid); err != nil {
			scratch.Close()
			return err
		}
	}
	if err := scratch.Sync(); err != nil {
		scratch.Close()
		return err
	}
	if err := scratch.Close(); err != nil {
		return err
	}
	return os.Rename(scratch.Name(), dst)
}

// backupFiles reads the two files the backup script names on its last
// lines, under either name: run as spool-backup.sh it writes the old ones.
//
// for good (ADR-0074)
func backupFiles(out string) (data, keys string) {
	for line := range strings.SplitSeq(out, "\n") {
		path, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch base := filepath.Base(path); {
		case (strings.HasPrefix(base, "rulo-data-") || strings.HasPrefix(base, "spool-data-")) && strings.HasSuffix(base, ".tar.gz"):
			data = path
		case (strings.HasPrefix(base, "rulo-keys-") || strings.HasPrefix(base, "spool-keys-")) && strings.HasSuffix(base, ".tar"):
			keys = path
		}
	}
	return data, keys
}

// obtain gets the build: built in the checkout as its owner, or a
// release downloaded and checked.
func (up *upgrader) obtain(ctx context.Context, p plan) (candidate, error) {
	if up.sourceBuild() {
		return up.build(ctx, p)
	}
	return up.download(ctx, p)
}

// buildPath puts the Node and Go a version manager installed on the
// owner's PATH. The build runs in a login shell that isn't interactive,
// which reads ~/.profile, and a stock ~/.bashrc returns before the lines
// nvm and its kind add there, so an npm the owner's terminal finds is
// missing from the build (#945). Each is loaded from its default place
// when it is there, and asdf 0.16+, which has no asdf.sh, by its shims;
// nothing is installed. It holds no "&&": the order tests read a script
// from its first one.
const buildPath = `export NVM_DIR="${NVM_DIR:-$HOME/.nvm}"; ` +
	`if [ -s "$NVM_DIR/nvm.sh" ]; then . "$NVM_DIR/nvm.sh" >/dev/null 2>&1; fi; ` +
	`for d in "$HOME/.local/share/fnm" "$HOME/.fnm"; do if [ -x "$d/fnm" ]; then eval "$("$d/fnm" env)"; fi; done; ` +
	`if [ -d "$HOME/.volta/bin" ]; then PATH="$HOME/.volta/bin:$PATH"; fi; ` +
	`if [ -s "$HOME/.asdf/asdf.sh" ]; then . "$HOME/.asdf/asdf.sh"; fi; ` +
	`if [ -d "${ASDF_DATA_DIR:-$HOME/.asdf}/shims" ]; then PATH="${ASDF_DATA_DIR:-$HOME/.asdf}/shims:$PATH"; fi; ` +
	`for d in /usr/local/go/bin "$HOME/go/bin"; do if [ -d "$d" ]; then PATH="$PATH:$d"; fi; done; export PATH; `

func (up *upgrader) asOwner(ctx context.Context, hub plan, script string) (string, error) {
	who := hub.owner.Username
	if up.asSelf() {
		// already the owner, with the owner's own environment
		who = ""
	}
	return up.host.Run(ctx, hostCmd{User: who, Login: true, Name: buildPath + "cd " + shellWord(hub.checkout) + " && " + script})
}

// buildTools is what a source build runs as the owner: make build needs
// git, make, go, node and npm, and make image a docker the owner reaches
// without sudo.
const buildTools = `for t in git make go node npm docker; do command -v "$t" >/dev/null || printf 'missing %s\n' "$t"; done; ` +
	`if command -v docker >/dev/null; then docker info >/dev/null 2>&1 || echo 'no docker'; fi`

// checkBuildTools refuses a source build whose tools the owner's login
// shell doesn't find, before the plan is shown and before anything
// stops, and says what to do about each (#945).
func (up *upgrader) checkBuildTools(ctx context.Context, p plan) error {
	out, err := up.asOwner(ctx, p, buildTools)
	if err != nil {
		return err
	}
	var missing []string
	noDocker := false
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		switch {
		case strings.HasPrefix(line, "missing "):
			missing = append(missing, strings.TrimPrefix(line, "missing "))
		case line == "no docker":
			noDocker = true
		}
	}
	who := p.owner.Username
	var problems []string
	if len(missing) > 0 {
		problems = append(problems, fmt.Sprintf("the build runs as %s in a login shell, which finds no %s. "+
			"nvm, fnm, volta and asdf are loaded from their default places; a tool installed anywhere else needs its PATH set in ~/.profile, not ~/.bashrc. "+
			"Check with: sudo runuser -l %s -c 'command -v %s'", who, strings.Join(missing, ", "), who, strings.Join(missing, " ")))
	}
	if noDocker {
		problems = append(problems, fmt.Sprintf("%s can't reach docker, which make image needs: sudo usermod -aG docker %s, then log in again", who, who))
	}
	if len(problems) > 0 {
		return errors.New("nothing changed: " + strings.Join(problems, "; and "))
	}
	return nil
}

func (up *upgrader) build(ctx context.Context, p plan) (candidate, error) {
	checkout := "git fetch --tags origin && git checkout " + p.tag
	if p.tag == "" {
		checkout = "git fetch --tags origin && git checkout main && git pull --ff-only origin main"
	}
	up.step("building in %s as %s", p.checkout, p.owner.Username)
	for _, script := range []string{checkout, "make build", p.unit.makeImage()} {
		if script != checkout {
			up.step("%s", script)
		}
		if _, err := up.asOwner(ctx, p, script); err != nil {
			return candidate{}, err
		}
	}
	described, err := up.asOwner(ctx, p, "git describe --tags --always --dirty")
	if err != nil {
		return candidate{}, err
	}
	// The checkout's owner can write its bin/, so the pair is copied once
	// into a directory of root's, and that copy is what is checked and
	// installed: nothing can swap it between the two.
	dir, err := os.MkdirTemp("", "rulo-upgrade-")
	if err != nil {
		return candidate{}, err
	}
	cand := candidate{version: strings.TrimSpace(described), cleanup: func() { _ = os.RemoveAll(dir) }}
	prog := checkoutBuild(p.checkout)
	for _, name := range []string{prog, prog + "-hook"} {
		if err := installFile(filepath.Join(p.checkout, "bin", name), filepath.Join(dir, name), nil); err != nil {
			return cand, err
		}
	}
	cand.spool, cand.hook = filepath.Join(dir, prog), filepath.Join(dir, prog+"-hook")
	github := filepath.Join(p.checkout, "bin", prog+"-github")
	if _, err := os.Stat(github); err == nil {
		cand.github = filepath.Join(dir, prog+"-github")
		if err := installFile(github, cand.github, nil); err != nil {
			return cand, err
		}
	}
	// the target's scripts, copied out of the owner's reach like the
	// binaries; a tag from before them leaves both "" (#1583)
	backup, restore := filepath.Join(p.checkout, "scripts", "spool-backup.sh"), filepath.Join(p.checkout, "scripts", "spool-restore.sh")
	if _, err := os.Stat(backup); err == nil {
		if _, err := os.Stat(restore); err == nil {
			cand.backup, cand.restore = filepath.Join(dir, "spool-backup.sh"), filepath.Join(dir, "spool-restore.sh")
			for src, dst := range map[string]string{backup: cand.backup, restore: cand.restore} {
				if err := installFile(src, dst, nil); err != nil {
					return cand, err
				}
			}
		}
	}
	return cand, nil
}

// shellWord quotes value as one word for a shell.
func shellWord(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// check asks the candidate, run as nobody, what it is: its version, the
// migrations it carries and, for a release, its images. It refuses a
// downgrade onto the data directory's database.
func (up *upgrader) check(ctx context.Context, p plan, cand candidate) error {
	dir, err := sharedCopy(cand.spool)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	bin := filepath.Join(dir, filepath.Base(cand.spool))
	asker := "nobody"
	if up.asSelf() {
		// a manual hub's own user, who runs the build next anyway: there
		// is no root to keep it from (ADR-0057's amendment of 2026-11-04)
		asker = ""
	}
	ask := func(args ...string) (string, error) {
		return up.host.Run(ctx, hostCmd{User: asker, Name: bin, Args: args})
	}

	printed, err := ask("--version")
	if fields := strings.Fields(printed); err != nil || len(fields) < 2 || fields[0] != filepath.Base(cand.spool) || fields[1] != cand.version {
		return fmt.Errorf("the new build says it is %q, want %s %s (%v)", strings.TrimSpace(printed), filepath.Base(cand.spool), cand.version, err)
	}

	listed, err := ask("migrations")
	if err != nil {
		return fmt.Errorf("the new build lists no migrations, so it predates %s upgrade; upgrade to it by hand (%s): %w", runName(), docsByHand, err)
	}
	carries, err := parseMigrations(listed)
	if err != nil {
		return err
	}
	if err := datadir.OneDB(p.unit.DataDir); err != nil {
		return err
	}
	applied, err := sqlite.AppliedMigrations(datadir.DBPath(p.unit.DataDir))
	if err != nil {
		return fmt.Errorf("reading the migrations %s has applied: %w", p.unit.DataDir, err)
	}
	for _, name := range applied {
		if !slices.Contains(carries, name) {
			return fmt.Errorf("refusing a downgrade: the database has applied %s, which %s doesn't know, and no release migrates a database back; roll back from a backup instead (%s)", name, cand.version, docsRollingBack)
		}
	}

	if cand.pulls != nil {
		images, err := ask("images")
		if err != nil {
			return fmt.Errorf("the release names no images: %w", err)
		}
		refs, err := parseImages(images)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			up.step("pulling %s", ref)
			if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"pull", ref}}); err != nil {
				return err
			}
		}
		copy(cand.pulls, refs)
	}

	// a target that carries its scripts installs them; one that doesn't
	// backs up through those already there (#1583)
	installed := []string{up.backupPath, up.restorePath}
	if up.scripts(cand) != nil {
		installed = nil
	}
	for _, script := range installed {
		if info, err := os.Stat(script); err != nil || info.Mode()&0o111 == 0 {
			return fmt.Errorf("%s isn't installed (%s): the upgrade backs up through it", script, docsBackupScripts)
		}
	}
	// the scripts run as the unit's User= (#1583): a name that isn't a user
	// here refuses now, before anything stops
	if _, err := up.scriptUser(p.unit); err != nil {
		return err
	}
	if err := os.MkdirAll(up.backupDir, 0o700); err != nil {
		return err
	}
	need, err := dirSize(p.unit.DataDir)
	if err != nil {
		return err
	}
	free, err := up.freeAt(up.backupDir)
	if err != nil {
		return err
	}
	if margin := uint64(1 << 30); free < uint64(need)+margin {
		return fmt.Errorf("%s has %d MiB free; the data directory is %d MiB, and the backup needs room for it", up.backupDir, free>>20, need>>20)
	}
	return nil
}

// parseMigrations reads `rulo migrations` strictly: a name a line, each
// matching the migrations' own pattern, or a refusal.
func parseMigrations(out string) ([]string, error) {
	var names []string
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if !sqlite.MigrationName.MatchString(line) {
			return nil, fmt.Errorf("the new build's migrations don't read as a list: %q", line)
		}
		names = append(names, line)
	}
	return names, nil
}

// parseImages reads `rulo images` strictly: two pulls by digest,
// workstation then egress, each tagged with the hub's own name, and no
// other line but a comment, as release-smoke.sh reads it. v0.6.0 printed
// its header on stdout, and a parser without the comment case refused
// every release (#1149). A build prints its images under the name it is
// run as, rulo or spool (ADR-0074), and all four lines name the same one.
func parseImages(out string) ([]string, error) {
	var pulls, tags []string
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		fields := strings.Fields(line)
		switch {
		case strings.HasPrefix(line, "#"):
		case len(fields) == 3 && fields[0] == "docker" && fields[1] == "pull" && imageRef.MatchString(fields[2]):
			pulls = append(pulls, fields[2])
		case len(fields) == 4 && fields[0] == "docker" && fields[1] == "tag" && imageRef.MatchString(fields[2]):
			tags = append(tags, fields[3])
		default:
			return nil, fmt.Errorf("the release's images don't read as pulls by digest: %q", line)
		}
	}
	for _, name := range []string{newName, oldName} { // until 1.1 (ADR-0074)
		workstation, egress := workstationImageFor(name), egressImageFor(name)
		if len(pulls) == 2 && strings.Contains(pulls[0], workstation+"@") && strings.Contains(pulls[1], egress+"@") {
			for _, tag := range tags {
				if tag != workstation && tag != egress {
					return nil, fmt.Errorf("the release tags its %s images as %q", name, tag)
				}
			}
			return pulls, nil
		}
	}
	return nil, fmt.Errorf("the release names %d images; want the workstation's and the egress proxy's", len(pulls))
}

// sharedCopy puts a copy of bin, mode 0555, in a fresh directory of
// root's, mode 0755: nobody can run it there but not replace it, and
// doesn't need to reach where the original is (ADR-0057).
func sharedCopy(bin string) (string, error) {
	dir, err := os.MkdirTemp("", "rulo-upgrade-run-")
	if err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	in, err := os.Open(bin)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Join(dir, filepath.Base(bin)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o555)
	if err == nil {
		_, err = io.Copy(out, in)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func dirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// healthHost is where the health check reaches a hub listening on listen:
// an unspecified address is reached on loopback.
func healthHost(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// healthy waits for the hub to answer /api/health and to name version on
// /api/version.
func (up *upgrader) healthy(ctx context.Context, unit hubUnit, version string, wait time.Duration) error {
	if unit.Manual && up.attention {
		defer up.blinkStart(unit, wait)()
	}
	base := "http://" + healthHost(unit.Listen)
	deadline := time.Now().Add(wait)
	var last error
	for {
		var health struct {
			OK bool `json:"ok"`
		}
		var build struct {
			Version string `json:"version"`
		}
		if err := up.getJSON(ctx, base+"/api/health", &health); err != nil {
			last = err
		} else if !health.OK {
			last = errors.New("/api/health doesn't answer ok")
		} else if err := up.getJSON(ctx, base+"/api/version", &build); err != nil {
			last = err
		} else if build.Version != version {
			last = fmt.Errorf("/api/version names %q, want %q", build.Version, version)
		} else {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("after %s: %w", wait, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(up.healthEvery):
		}
	}
}

func (up *upgrader) getJSON(ctx context.Context, url string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := up.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", url, resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(into)
}

// sourceBuild says the target is built from a checkout rather than
// downloaded: main always is, and a tag with --from-source.
func (up *upgrader) sourceBuild() bool { return up.target == "main" || up.fromSource != "" }

// within reports whether dir is root or inside it, as the backup script
// compares its --out with its --data-dir: absolute, cleaned, symlinks kept.
func within(dir, root string) (bool, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return false, err
	}
	if root, err = filepath.Abs(root); err != nil {
		return false, err
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false, nil
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))), nil
}

// previousTag names the images an upgrade started from, until the next.
const previousTag = "spool-previous"

// previousImage is the name an upgrade keeps image's current image under,
// its repository with previousTag: spool-workstation becomes
// spool-workstation:spool-previous.
func previousImage(image string) string {
	if at := strings.LastIndex(image, "@"); at >= 0 {
		image = image[:at]
	}
	if colon := strings.LastIndex(image, ":"); colon > strings.LastIndex(image, "/") {
		image = image[:colon]
	}
	return image + ":" + previousTag
}

// retagPrevious is the rollback's image step, as the command that does it
// by hand.
func (unit hubUnit) retagPrevious() string {
	return "docker tag " + previousImage(unit.WorkstationImage) + " " + unit.WorkstationImage + " && docker tag " + previousImage(unit.EgressImage) + " " + unit.EgressImage
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
