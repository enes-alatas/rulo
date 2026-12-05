//go:build !unix

package main

import (
	"errors"
	"os"
)

var errUpgradeUnix = errors.New(runName() + " upgrade runs on a systemd host only")

func freeBytes(string) (uint64, error) { return 0, errUpgradeUnix }

func fileOwner(string) (int, error) { return 0, errUpgradeUnix }

func openNoFollow(string) (*os.File, error) { return nil, errUpgradeUnix }
func ownLink(os.FileInfo, int) bool         { return false }

func fileIDs(os.FileInfo) (int, int, bool) { return 0, 0, false }
func oneName(os.FileInfo) bool             { return false }
