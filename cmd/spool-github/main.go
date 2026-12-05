// Command spool-github hands a loop's git and gh the GitHub token of the
// github-app connection it holds (#1054). Run as gh, through a link named
// gh ahead of the real one on PATH, it execs the real gh with GH_TOKEN set.
// Run otherwise, it is git's credential helper: spool-github get|store|erase.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/enes-alatas/spool/internal/githubhelper"
	"github.com/enes-alatas/spool/internal/version"
)

func main() {
	name := version.HelperName(os.Args[0], "github")
	if filepath.Base(os.Args[0]) == "gh" {
		self, err := os.Executable()
		if err == nil {
			// run as gh, it names the file the link leads to
			name = version.HelperName(self, "github")
			var path string
			var env []string
			if path, env, err = githubhelper.GH(self, os.Environ(), os.Getenv); err == nil {
				err = syscall.Exec(path, append([]string{"gh"}, os.Args[1:]...), env)
			}
		}
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		os.Exit(1)
	}
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "usage: %s get|store|erase (a git credential helper), or run as gh\n", name)
		os.Exit(2)
	}
	if err := githubhelper.Credential(os.Args[1], os.Stdin, os.Stdout, os.Getenv); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		os.Exit(1)
	}
}
