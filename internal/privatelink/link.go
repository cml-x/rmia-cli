// Package privatelink installs the remote side of a private link from the file the console gives
// (Download the file): WireGuard or IPsec (strongSwan). The environment opens the tunnel; this
// side waits for it.
package privatelink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/cml-x/rmia-cli/internal/remote"
)

type Engine string

const (
	WireGuard Engine = "wireguard"
	IPsec     Engine = "ipsec"
)

// Link is a file of the console, read.
type Link struct {
	Engine      Engine
	Name        string // name of the link in the console
	Environment string
	Config      string
	ListenPort  string // WireGuard only
}

var (
	header     = regexp.MustCompile(`(?m)^# Remote side of the link "([^"]+)" with the environment (\S+)\.\s*$`)
	listenPort = regexp.MustCompile(`(?m)^ListenPort\s*=\s*(\d+)\s*$`)
	// Values the console leaves to be filled, such as <identity of the remote side>.
	placeholder = regexp.MustCompile(`<[^<>\n]+>`)
	unsafeName  = regexp.MustCompile(`[^A-Za-z0-9_.-]`)
)

func Parse(content []byte) (Link, error) {
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	m := header.FindStringSubmatch(text)
	if m == nil {
		return Link{}, errors.New("this is not a file of a private link: download it again from the link in the console")
	}
	link := Link{Name: m[1], Environment: m[2], Config: text}
	switch {
	case strings.Contains(text, "[Interface]"):
		link.Engine = WireGuard
		if p := listenPort.FindStringSubmatch(text); p != nil {
			link.ListenPort = p[1]
		}
	case strings.Contains(text, "connections {"):
		link.Engine = IPsec
	default:
		return Link{}, errors.New("the file is neither WireGuard nor IPsec")
	}
	return link, nil
}

// unfilled lists the placeholders left in the lines that are not comments, apart from those the
// CLI fills itself.
func unfilled(config string, filledByCLI ...string) []string {
	var left []string
	for _, line := range strings.Split(config, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, p := range placeholder.FindAllString(line, -1) {
			if !contains(filledByCLI, p) && !contains(left, p) {
				left = append(left, p)
			}
		}
	}
	return left
}

func contains(values []string, v string) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}

// safeName makes a name a file or an interface can carry, at most max characters.
func safeName(name string, max int) string {
	clean := strings.Trim(unsafeName.ReplaceAllString(name, "-"), "-.")
	if clean == "" {
		clean = "rmia-link"
	}
	if len(clean) > max {
		clean = strings.TrimRight(clean[:max], "-.")
	}
	return clean
}

// Options of an installation. Name overrides the name of the interface or connection on the host.
type Options struct {
	Name      string
	SharedKey []byte // IPsec only, agreed with the environment
	Log       io.Writer
}

// Result is what the console needs back, and whether the environment is connected already.
type Result struct {
	Engine    Engine
	Name      string
	PublicKey string // WireGuard only
	Port      string
	Connected bool
}

// engine installs one kind of link. A new kind is one more engine in the map below.
type engine interface {
	install(ctx context.Context, r remote.Runner, link Link, o Options) (Result, error)
}

var engines = map[Engine]engine{
	WireGuard: wireguard{},
	IPsec:     ipsec{},
}

// Install sets the remote side up on the host, as root. It can be run again: the WireGuard key of
// the host is kept, and a service whose configuration did not change is not restarted.
func Install(ctx context.Context, r remote.Runner, link Link, o Options) (Result, error) {
	e, ok := engines[link.Engine]
	if !ok {
		return Result{}, fmt.Errorf("no installation for %s links", link.Engine)
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	return e.install(ctx, r, link, o)
}
