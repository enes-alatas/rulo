package main

import (
	"os"
	"path/filepath"
)

// The product's names: the binary is rulo, and a host upgraded from v0.9
// still runs it as spool, which the v0.9 upgrader requires of the build
// it installs (ADR-0074).
const (
	newName = "rulo"
	oldName = "spool" // until 1.1 (ADR-0074)
)

// runName is the name this binary answers to: spool when run as spool, so
// a v0.9 upgrader's checks and an operator's scripts keep working, and rulo
// otherwise.
func runName() string { return nameOf(os.Args[0]) }

func nameOf(arg0 string) string {
	if filepath.Base(arg0) == oldName {
		return oldName
	}
	return newName
}

// helperNames are a helper's file names beside a binary called bin: under
// bin's own name first, then under the other one, so a host upgraded from
// v0.9 finds spool-hook and a fresh one rulo-hook (ADR-0074).
func helperNames(bin, helper string) []string {
	own := nameOf(bin)
	return []string{own + "-" + helper, otherName(own) + "-" + helper}
}

// otherName is the product's name that name isn't: spool for rulo, and
// rulo for spool.
func otherName(name string) string {
	if name == newName {
		return oldName
	}
	return newName
}

// besideBin is where helper sits beside bin: the first of helperNames that
// exists, or bin's own name for it when neither does.
func besideBin(bin, helper string) string {
	names := helperNames(bin, helper)
	for _, name := range names {
		if info, err := os.Stat(filepath.Join(filepath.Dir(bin), name)); err == nil && !info.IsDir() {
			return filepath.Join(filepath.Dir(bin), name)
		}
	}
	return filepath.Join(filepath.Dir(bin), names[0])
}

// checkoutBuild is the name make gave the hub's binary in a checkout's
// bin/: rulo, or spool in a checkout from before the rename (ADR-0074).
// When both are there, the newer is the one the last build wrote, so a
// build of an older tag doesn't install a rulo left from a newer one.
func checkoutBuild(checkout string) string {
	newer, err := os.Stat(filepath.Join(checkout, "bin", newName))
	if err != nil || newer.IsDir() {
		return oldName
	}
	if older, err := os.Stat(filepath.Join(checkout, "bin", oldName)); err == nil && !older.IsDir() && older.ModTime().After(newer.ModTime()) {
		return oldName
	}
	return newName
}
