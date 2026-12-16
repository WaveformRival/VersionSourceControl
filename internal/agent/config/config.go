// Package config finds the files and names of the agent (docs/plan/04-agent.md §1, §2).
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"avcs/pkg/rpcproto"
)

// Names inside the agent home.
const (
	DBFileName    = "agent.db"
	LogsDir       = "logs"
	LogFileName   = "agent.log"
	RevisionsDir  = "revisions"
	homeDirName   = "AVCS"
	localAppData  = "LOCALAPPDATA"
	credsInMemory = "memory"
)

// Env is the source of the environment of the agent; tests replace it.
type Env struct {
	// Getenv reads a variable; nil is os.Getenv.
	Getenv func(string) string
	// SID returns the SID of the current Windows user; nil is the real one.
	SID func() (string, error)
}

func (e Env) get(name string) string {
	if e.Getenv != nil {
		return e.Getenv(name)
	}
	return os.Getenv(name)
}

func (e Env) sid() (string, error) {
	if e.SID != nil {
		return e.SID()
	}
	return currentSID()
}

// Config is what the agent needs to start.
type Config struct {
	// SID is the SID of the user of the process; the pipe is open to it alone.
	SID string
	// Home is %LOCALAPPDATA%\AVCS or AVCS_AGENT_HOME.
	Home string
	// PipeName is \\.\pipe\avcs-agent-<SID> or AVCS_PIPE_NAME.
	PipeName string
	// InstanceName names the single-instance mutex: Local\AVCS-Agent-<SID>, or
	// derived from the pipe name when the test variable is set, so that tests can
	// run several agents of one user.
	InstanceName string
	// MemoryCreds keeps the tokens in memory instead of the Credential Manager (AVCS_CREDS=memory).
	MemoryCreds bool
	// NoAutostart is AVCS_NO_AUTOSTART=1.
	NoAutostart bool
}

// Load reads the environment (04 §1).
func Load(e Env) (*Config, error) {
	c := &Config{
		MemoryCreds: e.get(rpcproto.EnvCredsStorage) == credsInMemory,
		NoAutostart: e.get(rpcproto.EnvNoAutostart) == "1",
	}
	c.Home = e.get(rpcproto.EnvAgentHome)
	if c.Home == "" {
		base := e.get(localAppData)
		if base == "" {
			return nil, errors.New("the variable LOCALAPPDATA is not set")
		}
		c.Home = filepath.Join(base, homeDirName)
	}
	if !filepath.IsAbs(c.Home) {
		return nil, fmt.Errorf("%s must be an absolute path: %q", rpcproto.EnvAgentHome, c.Home)
	}

	sid, err := e.sid()
	if err != nil {
		return nil, err
	}
	c.SID = sid
	c.PipeName = rpcproto.PipeName(sid)
	c.InstanceName = `Local\AVCS-Agent-` + sid
	if name := e.get(rpcproto.EnvPipeName); name != "" {
		c.PipeName = name
		c.InstanceName = `Local\AVCS-Agent-` + sanitize(name)
	}
	return c, nil
}

// sanitize keeps the letters, digits and dashes of a pipe name for a mutex name.
func sanitize(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			out = append(out, r)
		default:
			out = append(out, '_')
		}
	}
	return string(out)
}

// DBPath is the file agent.db.
func (c *Config) DBPath() string { return filepath.Join(c.Home, DBFileName) }

// LogPath is logs\agent.log.
func (c *Config) LogPath() string { return filepath.Join(c.Home, LogsDir, LogFileName) }

// RevisionsPath is the directory of the exported revisions.
func (c *Config) RevisionsPath() string { return filepath.Join(c.Home, RevisionsDir) }

// EndpointPath is agent-endpoint.json.
func (c *Config) EndpointPath() string { return filepath.Join(c.Home, rpcproto.EndpointFileName) }

// EnsureDirs creates the home, the logs and the revisions directories.
func (c *Config) EnsureDirs() error {
	for _, d := range []string{filepath.Join(c.Home, LogsDir), c.RevisionsPath()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}
	return nil
}
