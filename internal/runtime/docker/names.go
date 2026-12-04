package docker

import (
	"context"
	"errors"

	"github.com/enes-alatas/spool/internal/runtime"
)

// The names a hub gives docker objects, and the ones a hub before the
// rename gave them (ADR-0074). Until 1.1 the hub finds a loop's workstation
// under either name, and every object it makes carries both label sets, so
// that a filter on the old label still finds every object either build
// made.
const (
	workstationPrefix       = "rulo-ws-"
	legacyWorkstationPrefix = "spool-ws-" // until 1.1 (ADR-0074)

	labelPrefix       = "rulo."
	legacyLabelPrefix = "spool." // until 1.1 (ADR-0074)
)

// What a loop that moved left behind, as the upgrade finds it to remove
// (#1831): its home's volume under each name, and the file a finished copy
// ends with in the new one.
const (
	VolumePrefix       = workstationPrefix
	LegacyVolumePrefix = legacyWorkstationPrefix // until 1.1 (ADR-0074)
	HomeCopiedMarker   = homeCopiedMarker        // until 1.1 (ADR-0074)
	// LoopNetworkInfix joins a wall's name and a loop's id in the name of
	// that loop's network behind it
	LoopNetworkInfix = "-loop-"
)

// containerName is the name a loop's workstation is made under: its
// container, and its volume when the loop has none yet.
func containerName(loopID string) string { return workstationPrefix + loopID }

// legacyContainerName is the name a hub before the rename made a loop's
// workstation under, which the loop keeps until it is made again.
//
// until 1.1 (ADR-0074)
func legacyContainerName(loopID string) string { return legacyWorkstationPrefix + loopID }

// labels renders each "key=value" (a key without its prefix) under both
// prefixes, as the strings docker's --label takes.
func labels(pairs ...string) []string {
	out := make([]string, 0, 2*len(pairs))
	for _, pair := range pairs {
		out = append(out, labelPrefix+pair, legacyLabelPrefix+pair) // until 1.1 (ADR-0074)
	}
	return out
}

// labelFlags is labels as --label arguments.
func labelFlags(pairs ...string) []string {
	var argv []string
	for _, label := range labels(pairs...) {
		argv = append(argv, "--label", label)
	}
	return argv
}

// filterLabel is the label a docker filter finds objects by: the old one,
// which every object this hub or one before the rename made carries.
//
// until 1.1 (ADR-0074)
func filterLabel(pair string) string { return legacyLabelPrefix + pair }

// labelOf reads key (without its prefix) from an object's labels, under
// either prefix.
func labelOf(objectLabels map[string]string, key string) string {
	if value, ok := objectLabels[labelPrefix+key]; ok {
		return value
	}
	return objectLabels[legacyLabelPrefix+key] // until 1.1 (ADR-0074)
}

// workstation finds loopID's workstation container: under the name it was
// last found by, else the new name, else the old one. found is false when
// there is none, and name is then the one to make it under. Each name
// found is kept, so only a first look, or one after the container went,
// asks docker twice.
func (rt *Runtime) workstation(ctx context.Context, loopID string) (name string, state *containerState, err error) {
	for _, candidate := range rt.candidates(loopID) {
		state, err = rt.inspectState(ctx, candidate)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err == nil {
			rt.remember(loopID, candidate)
		}
		return candidate, state, err
	}
	rt.forget(loopID)
	return containerName(loopID), nil, errNotFound
}

// candidates are the names loopID's workstation container may have, the
// one it was last found by first, else the new one first.
func (rt *Runtime) candidates(loopID string) []string {
	names := []string{containerName(loopID), legacyContainerName(loopID)} // until 1.1 (ADR-0074)
	rt.namesMu.Lock()
	known := rt.containers[loopID]
	rt.namesMu.Unlock()
	if known == names[1] {
		names[0], names[1] = names[1], names[0]
	}
	return names
}

// container is the name to reach loopID's workstation by: the one it was
// last found by, or the one workstation finds now.
func (rt *Runtime) container(ctx context.Context, loopID string) string {
	rt.namesMu.Lock()
	known, ok := rt.containers[loopID]
	rt.namesMu.Unlock()
	if ok {
		return known
	}
	name, _, _ := rt.workstation(ctx, loopID)
	return name
}

func (rt *Runtime) remember(loopID, name string) {
	rt.namesMu.Lock()
	defer rt.namesMu.Unlock()
	if rt.containers == nil {
		rt.containers = map[string]string{}
	}
	rt.containers[loopID] = name
}

func (rt *Runtime) forget(loopID string) {
	rt.namesMu.Lock()
	defer rt.namesMu.Unlock()
	delete(rt.containers, loopID)
}

// homeVolume is the volume loopID's home is on, made ready for a
// workstation: the new one when only it exists, or when the home has
// moved to it; the old one, from before the rename, when the home can't
// move now and the old one is known to be current (moveHome), else an
// error; and a new one made for a loop with no home yet. A
// new volume beside an old one that lacks the copy's marker holds a copy
// cut short, and is never run on.
func (rt *Runtime) homeVolume(ctx context.Context, spec runtime.Spec) (string, error) {
	newName, oldName := containerName(spec.LoopID), legacyContainerName(spec.LoopID)
	newExists, err := rt.volumeExists(ctx, newName)
	if err != nil {
		return "", err
	}
	oldExists, err := rt.volumeExists(ctx, oldName) // until 1.1 (ADR-0074)
	if err != nil {
		return "", err
	}
	if oldExists {
		moved, err := rt.moveHome(ctx, spec, newExists)
		switch {
		case err != nil:
			return "", err
		case moved:
			return newName, nil
		default:
			return oldName, nil
		}
	}
	if newExists {
		return newName, nil
	}
	volumeArgv := append([]string{"volume", "create"}, labelArgs(spec)...)
	if _, err := rt.command(ctx, queryTimeout, append(volumeArgv, newName)...); err != nil {
		return "", err
	}
	return newName, nil
}

func (rt *Runtime) volumeExists(ctx context.Context, name string) (bool, error) {
	_, err := rt.command(ctx, queryTimeout, "volume", "inspect", "--format", "{{.Name}}", name)
	if err == nil {
		return true, nil
	}
	if notFound(err) {
		return false, nil
	}
	return false, err
}
