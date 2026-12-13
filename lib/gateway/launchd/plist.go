package launchd

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// Label is the launch agent's label.
const Label = "dev.wisp.daemon"

// Job describes the launch agent.
type Job struct {
	Label   string
	Program string            // absolute path to the wisp executable
	Args    []string          // ["_daemon"]; ProgramArguments is Program, then Args
	Env     map[string]string // EnvironmentVariables
	LogPath string            // StandardOutPath and StandardErrorPath
}

// PlistPath is where the launch agent's plist lives under home.
func PlistPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", Label+".plist")
}

const plistHeader = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`

// Plist renders the job with RunAtLoad true, KeepAlive {SuccessfulExit:
// false} and ThrottleInterval 1, keys sorted. The short throttle lets launchd
// start wispd again a second after it exits to restart, not ten. It refuses
// a relative Program.
func Plist(j Job) ([]byte, error) {
	if !filepath.IsAbs(j.Program) {
		return nil, fmt.Errorf("launchd: program %q is not an absolute path", j.Program)
	}
	if j.Label == "" {
		return nil, errors.New("launchd: empty label")
	}
	var b bytes.Buffer
	b.WriteString(plistHeader)
	if len(j.Env) > 0 {
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		keys := make([]string, 0, len(j.Env))
		for k := range j.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", esc(k), esc(j.Env[k]))
		}
		b.WriteString("\t</dict>\n")
	}
	b.WriteString("\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	fmt.Fprintf(&b, "\t<key>Label</key>\n\t<string>%s</string>\n", esc(j.Label))
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range append([]string{j.Program}, j.Args...) {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", esc(a))
	}
	b.WriteString("\t</array>\n\t<key>RunAtLoad</key>\n\t<true/>\n")
	if j.LogPath != "" {
		fmt.Fprintf(&b, "\t<key>StandardErrorPath</key>\n\t<string>%s</string>\n", esc(j.LogPath))
		fmt.Fprintf(&b, "\t<key>StandardOutPath</key>\n\t<string>%s</string>\n", esc(j.LogPath))
	}
	b.WriteString("\t<key>ThrottleInterval</key>\n\t<integer>1</integer>\n")
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes(), nil
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
