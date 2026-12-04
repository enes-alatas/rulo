package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// langfuseHost answers the docker commands the Langfuse move runs, from
// a host with one langfuse-web container whose labels name dir.
type langfuseHost struct {
	labels     map[string]string
	containers int
	networks   map[string]bool
	composeErr error
	stopped    bool
	ran        []hostCmd
}

func (host *langfuseHost) Run(_ context.Context, cmd hostCmd) (string, error) {
	host.ran = append(host.ran, cmd)
	args := strings.Join(cmd.Args, " ")
	switch {
	case strings.HasPrefix(args, "ps -a --filter label=com.docker.compose.service=langfuse-web"):
		return strings.Repeat("c0ffee\n", host.containers), nil
	case strings.HasPrefix(args, "inspect --format {{.State.Running}} {{json .Config.Labels}} c0ffee"):
		out, _ := json.Marshal(host.labels)
		return map[bool]string{true: "false", false: "true"}[host.stopped] + " " + string(out) + "\n", nil
	case strings.HasPrefix(args, "network inspect"):
		if host.networks[cmd.Args[len(cmd.Args)-1]] {
			return cmd.Args[len(cmd.Args)-1] + "\n", nil
		}
		return "", errors.New("no such network")
	case strings.HasPrefix(args, "compose "):
		return "", host.composeErr
	}
	return "", errors.New("unexpected: " + cmd.String())
}

func (host *langfuseHost) composed() []hostCmd {
	var out []hostCmd
	for _, cmd := range host.ran {
		if len(cmd.Args) > 0 && cmd.Args[0] == "compose" {
			out = append(out, cmd)
		}
	}
	return out
}

const langfuseEnvV09 = "# langfuse-setup.sh, 0600\nPOSTGRES_PASSWORD=synthetic-not-a-secret\nSPOOL_EGRESS_NETWORK=spool-egress\nLANGFUSE_INIT_USER_EMAIL=you@example.com\n"

// langfuseCheckout lays out a checkout's docker/langfuse as the setup
// script leaves it, and a host whose Langfuse came up from it.
func langfuseCheckout(t *testing.T, env, compose string) (dir string, host *langfuseHost) {
	t.Helper()
	dir = t.TempDir()
	lf := filepath.Join(dir, "docker", "langfuse")
	if err := os.MkdirAll(lf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lf, "langfuse.env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lf, "compose.yml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	host = &langfuseHost{
		containers: 1,
		labels: map[string]string{
			"com.docker.compose.service":                  "langfuse-web",
			"com.docker.compose.project":                  "langfuse",
			"com.docker.compose.project.working_dir":      lf,
			"com.docker.compose.project.config_files":     filepath.Join(lf, "compose.yml"),
			"com.docker.compose.project.environment_file": filepath.Join(lf, "langfuse.env"),
		},
		networks: map[string]bool{"rulo-egress": true, "spool-egress": true},
	}
	return dir, host
}

const composeNow = "    name: ${RULO_EGRESS_NETWORK:-${SPOOL_EGRESS_NETWORK:-rulo-egress}}\n"

func langfuseUpgrader(host upgradeHost) (*upgrader, *bytes.Buffer) {
	var out bytes.Buffer
	return &upgrader{host: host, out: &out}, &out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestUpgradeMovesLangfuseToTheNewWall(t *testing.T) {
	dir, host := langfuseCheckout(t, langfuseEnvV09, composeNow)
	envFile := filepath.Join(dir, "docker", "langfuse", "langfuse.env")
	up, out := langfuseUpgrader(host)

	up.moveLangfuse(context.Background(), hubUnit{EgressImage: "rulo-egress"})

	want := strings.Replace(langfuseEnvV09, "SPOOL_EGRESS_NETWORK=spool-egress", "RULO_EGRESS_NETWORK=rulo-egress", 1)
	if got := readFile(t, envFile); got != want {
		t.Fatalf("env file:\n%s\nwant:\n%s", got, want)
	}
	info, err := os.Stat(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600 kept", info.Mode().Perm())
	}
	composed := host.composed()
	if len(composed) != 1 {
		t.Fatalf("compose ran %d times, want once: %v", len(composed), host.ran)
	}
	lf := filepath.Join(dir, "docker", "langfuse")
	wantArgs := "compose -p langfuse --project-directory " + lf + " -f " + filepath.Join(lf, "compose.yml") + " --env-file " + envFile + " --profile langfuse up -d --wait"
	if got := strings.Join(composed[0].Args, " "); got != wantArgs || composed[0].User != "" {
		t.Errorf("compose: %q as %q, want %q as the upgrade's own user", got, composed[0].User, wantArgs)
	}
	for _, said := range []string{"the one file of yours the upgrade edits", envFile, "Langfuse is up on the new wall"} {
		if !strings.Contains(out.String(), said) {
			t.Errorf("output lacks %q:\n%s", said, out)
		}
	}
	if leftover, _ := filepath.Glob(filepath.Join(lf, ".langfuse.env.*")); len(leftover) != 0 {
		t.Errorf("scratch files left: %v", leftover)
	}
}

func TestUpgradeDryRunShowsTheLangfuseMoveAndChangesNothing(t *testing.T) {
	dir, host := langfuseCheckout(t, langfuseEnvV09, composeNow)
	envFile := filepath.Join(dir, "docker", "langfuse", "langfuse.env")
	up, _ := langfuseUpgrader(host)

	line := up.findLangfuse(context.Background(), hubUnit{EgressImage: "spool-egress"}).planLine()

	for _, said := range []string{`"SPOOL_EGRESS_NETWORK=spool-egress"`, `"RULO_EGRESS_NETWORK=rulo-egress"`, "docker compose -p langfuse", "only warns"} {
		if !strings.Contains(line, said) {
			t.Errorf("plan line lacks %q: %s", said, line)
		}
	}
	if got := readFile(t, envFile); got != langfuseEnvV09 {
		t.Errorf("the dry run changed the file:\n%s", got)
	}
	if len(host.composed()) != 0 {
		t.Errorf("the dry run ran compose: %v", host.ran)
	}
}

func TestUpgradeKeepsAnImageSuffixInTheLangfuseWall(t *testing.T) {
	env := strings.Replace(langfuseEnvV09, "=spool-egress\n", "=spool-egress-itest\n", 1)
	dir, host := langfuseCheckout(t, env, composeNow)
	host.networks["rulo-egress-itest"] = true
	up, _ := langfuseUpgrader(host)

	up.moveLangfuse(context.Background(), hubUnit{EgressImage: "rulo-egress-itest:dev"})

	if got := readFile(t, filepath.Join(dir, "docker", "langfuse", "langfuse.env")); !strings.Contains(got, "\nRULO_EGRESS_NETWORK=rulo-egress-itest\n") {
		t.Errorf("env file:\n%s", got)
	}
}

func TestUpgradeLeavesLangfuseAlone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     string
		compose string
		change  func(t *testing.T, dir string, host *langfuseHost)
		says    string // "" for nothing at all
	}{
		{name: "no Langfuse", env: langfuseEnvV09, compose: composeNow,
			change: func(_ *testing.T, _ string, host *langfuseHost) { host.containers = 0 }},
		{name: "already moved", env: strings.Replace(langfuseEnvV09, "SPOOL_EGRESS_NETWORK=spool-egress", "RULO_EGRESS_NETWORK=rulo-egress", 1), compose: composeNow},
		{name: "no network line", env: "POSTGRES_PASSWORD=synthetic-not-a-secret\n", compose: composeNow},
		{name: "a custom network", env: strings.Replace(langfuseEnvV09, "=spool-egress\n", "=my-wall\n", 1), compose: composeNow,
			says: "isn't the old wall spool-egress"},
		{name: "a compose file from before the rename", env: langfuseEnvV09, compose: "    name: ${SPOOL_EGRESS_NETWORK:-spool-egress}\n",
			says: "reads no RULO_EGRESS_NETWORK yet"},
		{name: "no new wall yet", env: langfuseEnvV09, compose: composeNow,
			change: func(_ *testing.T, _ string, host *langfuseHost) { delete(host.networks, "rulo-egress") },
			says:   "the hub's wall rulo-egress isn't there yet"},
		{name: "two Langfuses", env: langfuseEnvV09, compose: composeNow,
			change: func(_ *testing.T, _ string, host *langfuseHost) { host.containers = 2 },
			says:   "can't tell which file is the hub's"},
		{name: "an env file that is a symlink", env: langfuseEnvV09, compose: composeNow,
			change: func(t *testing.T, dir string, host *langfuseHost) {
				lf := filepath.Join(dir, "docker", "langfuse")
				if err := os.Rename(filepath.Join(lf, "langfuse.env"), filepath.Join(lf, "real.env")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("real.env", filepath.Join(lf, "langfuse.env")); err != nil {
					t.Fatal(err)
				}
			},
			says: "is left as it is"},
		{name: "an env file with a second name", env: langfuseEnvV09, compose: composeNow,
			change: func(t *testing.T, dir string, host *langfuseHost) {
				lf := filepath.Join(dir, "docker", "langfuse")
				if err := os.Link(filepath.Join(lf, "langfuse.env"), filepath.Join(dir, "elsewhere")); err != nil {
					t.Fatal(err)
				}
			},
			says: "not a regular file with one name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, host := langfuseCheckout(t, tc.env, tc.compose)
			if tc.change != nil {
				tc.change(t, dir, host)
			}
			lf := filepath.Join(dir, "docker", "langfuse")
			before := map[string]string{}
			entries, _ := os.ReadDir(lf)
			for _, entry := range entries {
				before[entry.Name()] = readFile(t, filepath.Join(lf, entry.Name()))
			}
			up, out := langfuseUpgrader(host)

			up.moveLangfuse(context.Background(), hubUnit{EgressImage: "rulo-egress"})

			for name, body := range before {
				if got := readFile(t, filepath.Join(lf, name)); got != body {
					t.Errorf("%s changed:\n%s", name, got)
				}
			}
			if after, _ := os.ReadDir(lf); len(after) != len(entries) {
				t.Errorf("%d files in %s, was %d", len(after), lf, len(entries))
			}
			if len(host.composed()) != 0 {
				t.Errorf("compose ran: %v", host.ran)
			}
			switch {
			case tc.says == "" && out.Len() != 0:
				t.Errorf("said something: %s", out)
			case tc.says != "" && !strings.Contains(out.String(), tc.says):
				t.Errorf("output lacks %q:\n%s", tc.says, out)
			}
		})
	}
}

func TestUpgradeLangfuseComposeFailureOnlyWarns(t *testing.T) {
	_, host := langfuseCheckout(t, langfuseEnvV09, composeNow)
	host.composeErr = errors.New("exit status 1")
	up, out := langfuseUpgrader(host)

	up.moveLangfuse(context.Background(), hubUnit{EgressImage: "rulo-egress"})

	if !strings.Contains(out.String(), "warning: Langfuse didn't come up again") || !strings.Contains(out.String(), "run that command yourself") {
		t.Errorf("output:\n%s", out)
	}
}

func TestUpgradeFindsLangfuseEnvFileRelativeToItsProject(t *testing.T) {
	dir, host := langfuseCheckout(t, langfuseEnvV09, composeNow)
	// compose records the paths it was given, from where it ran
	host.labels["com.docker.compose.project.working_dir"] = dir
	host.labels["com.docker.compose.project.config_files"] = "docker/langfuse/compose.yml"
	delete(host.labels, "com.docker.compose.project.environment_file")
	up, _ := langfuseUpgrader(host)

	move := up.findLangfuse(context.Background(), hubUnit{EgressImage: "rulo-egress"})

	if want := filepath.Join(dir, "docker", "langfuse", "langfuse.env"); move == nil || move.skip != "" || move.file != want {
		t.Fatalf("found %+v, want the file %s", move, want)
	}
}

// A Langfuse the operator stopped gets the new line but stays stopped:
// ps -a finds it too, and the upgrade starts nothing that wasn't up.
func TestUpgradeLeavesAStoppedLangfuseStopped(t *testing.T) {
	dir, host := langfuseCheckout(t, langfuseEnvV09, composeNow)
	host.stopped = true
	up, out := langfuseUpgrader(host)

	if line := up.findLangfuse(context.Background(), hubUnit{EgressImage: "rulo-egress"}).planLine(); !strings.Contains(line, "leave Langfuse stopped") || strings.Contains(line, "docker compose") {
		t.Errorf("plan line: %s", line)
	}
	up.moveLangfuse(context.Background(), hubUnit{EgressImage: "rulo-egress"})

	if got := readFile(t, filepath.Join(dir, "docker", "langfuse", "langfuse.env")); !strings.Contains(got, "\nRULO_EGRESS_NETWORK=rulo-egress\n") {
		t.Errorf("env file:\n%s", got)
	}
	if len(host.composed()) != 0 {
		t.Errorf("compose ran for a stopped Langfuse: %v", host.ran)
	}
	if !strings.Contains(out.String(), "stays stopped") {
		t.Errorf("output:\n%s", out)
	}
}
