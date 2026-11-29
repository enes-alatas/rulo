package egress

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"sync"
)

// ProxyFile is what the hub copies into the proxy: the operator's extra
// hosts (#542), and every docker loop by the proxy's address on its
// network, with its team's extra hosts (ADR-0066, #1737). Only a request
// from a loop the file names reaches the operator's hosts and its team's;
// any other gets the proxy's own list alone.
type ProxyFile struct {
	Fleet []string    `json:"fleet,omitempty"`
	Loops []ProxyLoop `json:"loops,omitempty"`
}

// ProxyLoop is one docker loop as the proxy sees it: its own address on the
// loop's network, the loop, and the extra hosts the loop's team opens, on
// top of the fleet's.
type ProxyLoop struct {
	Address string   `json:"address"`
	ID      string   `json:"id"`
	Team    []string `json:"team,omitempty"`
}

// FleetFile reads a ProxyFile and re-reads it whenever it changes, so the
// hub can give the fleet a host without recreating the proxy, which would
// cut every loop's open tunnels.
type FleetFile struct {
	path string
	log  *slog.Logger

	mu    sync.Mutex
	sum   [sha256.Size]byte // of the last bytes parsed
	fleet *Allowlist
	loops []namedLoop
}

// namedLoop is a ProxyLoop as parsed: team is nil for a loop whose team
// opens nothing, or which is in none.
type namedLoop struct {
	address string
	id      string
	team    *Allowlist
}

// fleetRead is what one read of the file gives a request: the operator's
// extra hosts and the loops it names.
type fleetRead struct {
	fleet *Allowlist
	loops []namedLoop
}

// NewFleetFile reads path lazily, at the first request. A missing file
// gives every loop the allowlist the proxy started with alone.
func NewFleetFile(path string, log *slog.Logger) *FleetFile {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &FleetFile{path: path, log: log}
}

// current is the file as it reads now; the zero read when there is none.
func (file *FleetFile) current() fleetRead {
	if file == nil {
		return fleetRead{}
	}
	file.mu.Lock()
	defer file.mu.Unlock()
	file.reload()
	return fleetRead{fleet: file.fleet, loops: file.loops}
}

// addresses are the proxy's addresses the read names a loop at, in its
// order.
func (read fleetRead) addresses() []string {
	addresses := make([]string, len(read.loops))
	for i, loop := range read.loops {
		addresses[i] = loop.address
	}
	return addresses
}

// reload re-reads the file at every request and re-parses it when its bytes
// moved. A stamp would not do: docker cp keeps a tar header's whole-second
// mtime, so two rewrites of one size in a second look alike. The file is a
// few lines. One that can't be read or parsed keeps what was read last: a
// half-written copy must not take the fleet's hosts away.
func (file *FleetFile) reload() {
	data, err := os.ReadFile(file.path)
	if errors.Is(err, fs.ErrNotExist) {
		file.fleet, file.loops, file.sum = nil, nil, [sha256.Size]byte{}
		return
	}
	if err != nil {
		file.log.Warn("fleet file unreadable; keeping the last one read", "err", err)
		return
	}
	sum := sha256.Sum256(data)
	if sum == file.sum {
		return
	}
	var parsed ProxyFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		file.log.Warn("fleet file unreadable; keeping the last one read", "err", err)
		return
	}
	var fleet *Allowlist
	if len(parsed.Fleet) > 0 {
		fleet = New(parsed.Fleet)
	}
	loops := make([]namedLoop, 0, len(parsed.Loops))
	for _, loop := range parsed.Loops {
		named := namedLoop{address: loop.Address, id: loop.ID}
		if len(loop.Team) > 0 {
			named.team = New(loop.Team)
		}
		loops = append(loops, named)
	}
	file.fleet, file.loops, file.sum = fleet, loops, sum
	file.log.Info("fleet file read", "fleet", len(parsed.Fleet), "loops", len(parsed.Loops))
}
