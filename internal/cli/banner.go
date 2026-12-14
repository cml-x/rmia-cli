package cli

import (
	"strings"
)

// The name of the CLI in large letters, shown to a person in a terminal by rmia alone and by
// rmia --version, never to a pipe, a script or an agent.
var bannerLetters = []string{
	"██████╗ ███╗   ███╗██╗ █████╗ ",
	"██╔══██╗████╗ ████║██║██╔══██╗",
	"██████╔╝██╔████╔██║██║███████║",
	"██╔══██╗██║╚██╔╝██║██║██╔══██║",
	"██║  ██║██║ ╚═╝ ██║██║██║  ██║",
	"╚═╝  ╚═╝╚═╝     ╚═╝╚═╝╚═╝  ╚═╝",
}

const (
	brandBlue = "\x1b[38;2;15;98;254m"
	softGray  = "\x1b[38;2;141;141;141m"
	plain     = "\x1b[0m"
)

// banner draws the name, with the version and the platform beside the last two lines; color
// says whether the terminal shows colors (not with NO_COLOR).
func banner(version, platform string, color bool) string {
	paint := func(code, s string) string {
		if !color || s == "" {
			return s
		}
		return code + s + plain
	}
	side := []string{"cli", "v" + strings.TrimPrefix(version, "v")}
	if platform != "" {
		side[1] += " · " + strings.TrimPrefix(platform, "https://")
	}
	var b strings.Builder
	b.WriteString("\n")
	for i, line := range bannerLetters {
		b.WriteString(paint(brandBlue, line))
		if at := i - (len(bannerLetters) - len(side)); at >= 0 {
			b.WriteString("   " + paint(softGray, side[at]))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
	return b.String()
}

// bannerFor is the banner of this run, or nothing when the output is not a terminal.
func bannerFor(d Deps) string {
	if !d.Terminal {
		return ""
	}
	platform := ""
	if d.Context != nil {
		if c, err := d.Context.Load(); err == nil {
			platform = c.PlatformURL
		}
	}
	return banner(d.Version, platform, d.Color)
}
