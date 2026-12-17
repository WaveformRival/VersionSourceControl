package main

import (
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"avcs/internal/genproject"
	"avcs/pkg/api/apierr"
	"avcs/pkg/rpcproto"
)

// envPassword is the password of the logins of soak; a flag would leave it in
// the history of the shell.
const envPassword = "AVCS_DEV_PASSWORD" //nolint:gosec // G101: the name of the variable, not a password

// soakFiles is how many assets are made in a repository that has none.
const soakFiles = 40

type soakOptions struct {
	server, repo, logins, pin, agentExe, dir, password string
	clients, files                                     int
	duration                                           time.Duration
	seed                                               uint64
}

// soakReport is what soak prints (08 §9, R6).
type soakReport struct {
	Clients    int            `json:"clients"`
	Seconds    float64        `json:"seconds"`
	Operations map[string]int `json:"operations"`
	// Errors counts the answers with an error by code. Several clients on the
	// same files get some of them; INTERNAL is never expected.
	Errors map[string]int `json:"errors"`
	// AgentMemoryGrowthPercent is the largest growth of the working set of an
	// agent between its clone and the end.
	AgentMemoryGrowthPercent float64 `json:"agent_memory_growth_percent"`
}

type soak struct {
	o soakOptions

	mu  sync.Mutex
	rep soakReport
}

type soakClient struct {
	a     *agent
	ws    string
	root  string
	proc  *exec.Cmd
	done  chan struct{}
	start uint64 // working set after the clone
	rnd   *rand.Rand
	seed  uint64
}

func soakCmd(ctx context.Context, args []string, e env) error {
	o := soakOptions{}
	err := flags(e, args, func(f *flag.FlagSet) {
		f.StringVar(&o.server, "server", "", "server URL")
		f.StringVar(&o.repo, "repo", "", "repository")
		f.StringVar(&o.logins, "logins", "", "logins, comma separated, shared out among the clients")
		f.StringVar(&o.pin, "pin", "", "certificate fingerprint of a self-signed server")
		f.StringVar(&o.agentExe, "agent", "", "avcs-agent.exe")
		f.StringVar(&o.dir, "dir", "", "folder of the agents and working copies")
		f.IntVar(&o.clients, "clients", 10, "agents")
		f.DurationVar(&o.duration, "duration", 48*time.Hour, "how long")
		f.Uint64Var(&o.seed, "seed", 42, "seed")
		f.IntVar(&o.files, "files", 500, "assets the repository grows to")
	}, "server", "repo", "logins", "agent", "dir")
	if err != nil {
		return err
	}
	if o.clients < 1 || o.duration <= 0 || o.files < 1 {
		return errUsage
	}
	if o.password = e.getenv(envPassword); o.password == "" {
		return errors.New("set " + envPassword)
	}
	if o.dir, err = filepath.Abs(o.dir); err != nil {
		return err
	}
	s := &soak{o: o, rep: soakReport{Clients: o.clients, Operations: map[string]int{}, Errors: map[string]int{}}}
	if err := s.run(ctx); err != nil {
		return err
	}
	if err := printJSON(e.out, s.rep); err != nil {
		return err
	}
	if n := s.rep.Errors[string(apierr.Internal)]; n > 0 {
		return fmt.Errorf("%d INTERNAL errors", n)
	}
	return nil
}

func (s *soak) run(ctx context.Context) error {
	var clients []*soakClient
	defer func() {
		for _, c := range clients {
			c.stop(ctx)
		}
	}()
	// One after another: the first one fills an empty repository for the others.
	for i := range s.o.clients {
		c, err := s.startClient(ctx, i)
		if c != nil {
			clients = append(clients, c)
		}
		if err != nil {
			return fmt.Errorf("client %d: %w", i, err)
		}
	}

	started := time.Now()
	work, cancel := context.WithTimeout(ctx, s.o.duration)
	defer cancel()
	var wg sync.WaitGroup
	for _, c := range clients {
		wg.Go(func() {
			// An operation that has begun is finished: the deadline is checked between them.
			for work.Err() == nil {
				if !s.step(ctx, c) {
					return
				}
			}
		})
	}
	wg.Wait()
	s.rep.Seconds = seconds(started)

	for _, c := range clients {
		now, err := workingSet(c.a.pid)
		if err != nil || c.start == 0 {
			continue
		}
		growth := (float64(now) - float64(c.start)) / float64(c.start) * 100
		s.rep.AgentMemoryGrowthPercent = max(s.rep.AgentMemoryGrowthPercent, growth)
	}
	return ctx.Err()
}

// startClient runs an agent of its own, logs it in and clones the repository.
func (s *soak) startClient(ctx context.Context, i int) (*soakClient, error) {
	base := filepath.Join(s.o.dir, fmt.Sprintf("client%02d", i))
	home, root := filepath.Join(base, "home"), filepath.Join(base, "ws")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", home, err)
	}
	pipe := `\\.\pipe\avcs-soak-` + uuid.NewString()
	c := &soakClient{root: root, done: make(chan struct{}), seed: s.o.seed + uint64(i)} //nolint:gosec // G115: i is small
	c.rnd = rand.New(rand.NewPCG(s.o.seed, uint64(i)))                                  //nolint:gosec // G404, G115: a reproducible load
	c.proc = exec.Command(s.o.agentExe)                                                 //nolint:gosec,noctx // G204: the developer names the agent; it is stopped by stop
	c.proc.Env = append(os.Environ(), rpcproto.EnvAgentHome+"="+home, rpcproto.EnvPipeName+"="+pipe,
		rpcproto.EnvCredsStorage+"=memory", rpcproto.EnvNoAutostart+"=1")
	if err := c.proc.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", s.o.agentExe, err)
	}
	go func() {
		_ = c.proc.Wait() // only reaps the agent; stop asks it to end
		close(c.done)
	}()

	a, err := dialRetry(ctx, pipe)
	if err != nil {
		return c, err
	}
	c.a = a

	params := rpcproto.ServerParams{ServerURL: s.o.server}
	if s.o.pin != "" {
		trust := rpcproto.TrustCertParams{ServerURL: s.o.server, Fingerprint: s.o.pin}
		if err := a.call(ctx, rpcproto.MethodAuthTrustCert, trust, nil); err != nil {
			return c, err
		}
	} else if err := a.call(ctx, rpcproto.MethodAuthProbe, params, nil); err != nil {
		return c, err
	}
	logins := strings.Split(s.o.logins, ",")
	login := rpcproto.AuthLoginParams{ServerURL: s.o.server, Login: strings.TrimSpace(logins[i%len(logins)]), Password: s.o.password}
	if err := a.call(ctx, rpcproto.MethodAuthLogin, login, nil); err != nil {
		return c, err
	}
	var ws rpcproto.WorkspaceCreateResult
	err = a.call(ctx, rpcproto.MethodWorkspaceCreate, rpcproto.WorkspaceCreateParams{
		ServerURL: s.o.server, Repo: s.o.repo, Branch: "main", RootPath: root,
		Name: filepath.Base(base), Mode: rpcproto.ModeClone, OpID: opID(),
	}, &ws)
	if err != nil {
		return c, err
	}
	c.ws = ws.ID
	if i == 0 {
		if err := c.fill(ctx); err != nil {
			return c, fmt.Errorf("fill the repository: %w", err)
		}
	}
	if c.start, err = workingSet(a.pid); err != nil {
		c.start = 0 // no measure on this system
	}
	return c, nil
}

// newAsset writes a new small asset and returns its path.
func (c *soakClient) newAsset() (string, error) {
	rel := fmt.Sprintf("Content/Soak/S_%016x.uasset", c.rnd.Uint64())
	path := filepath.Join(c.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", err
	}
	data := make([]byte, 4<<10+c.rnd.IntN(60<<10))
	var key [32]byte
	binary.LittleEndian.PutUint64(key[:], c.rnd.Uint64())
	_, _ = rand.NewChaCha8(key).Read(data)       // always fills the buffer
	return path, os.WriteFile(path, data, 0o644) //nolint:gosec // G306: a file of a test working copy
}

func (c *soakClient) commit(ctx context.Context, paths ...string) error {
	return c.a.call(ctx, rpcproto.MethodCommitCreate, rpcproto.CommitParams{
		WorkspaceID: c.ws, Paths: paths, Message: "soak", OpID: opID(),
	}, nil)
}

func (c *soakClient) fill(ctx context.Context) error {
	list, err := genproject.Assets(c.root, 0)
	if err != nil || len(list) > 0 {
		return err
	}
	for range soakFiles {
		if _, err := c.newAsset(); err != nil {
			return err
		}
	}
	return c.commit(ctx, c.root)
}

func (c *soakClient) sync(ctx context.Context) error {
	var res rpcproto.SyncResult
	if err := c.a.call(ctx, rpcproto.MethodSyncRun, rpcproto.SyncParams{WorkspaceID: c.ws, OpID: opID()}, &res); err != nil {
		return err
	}
	if len(res.Conflicts) == 0 {
		return nil
	}
	return c.a.call(ctx, rpcproto.MethodConflictsResolve, rpcproto.ResolveParams{
		WorkspaceID: c.ws, Paths: res.Conflicts, Resolution: rpcproto.ResolveTheirs, OpID: opID(),
	}, nil)
}

// step does one random operation; false ends the client, when its agent is gone.
func (s *soak) step(ctx context.Context, c *soakClient) bool {
	var name string
	var err error
	switch n := c.rnd.IntN(10); {
	case n < 4:
		name, err = "sync", c.sync(ctx)
	case n < 8:
		name, err = "edit", c.edit(ctx, n < 7)
	default:
		name, err = "add", c.add(ctx, s.o.files)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.rep.Operations[name]++
	if err == nil {
		return true
	}
	var re *rpcproto.Error
	if !errors.As(err, &re) {
		s.rep.Errors["TRANSPORT"]++
		return false
	}
	s.rep.Errors[re.Code]++
	return true
}

// edit locks an asset and then changes and commits it, or only releases it.
func (c *soakClient) edit(ctx context.Context, change bool) error {
	if err := c.sync(ctx); err != nil {
		return err
	}
	list, err := genproject.Assets(c.root, 0)
	if err != nil || len(list) == 0 {
		return err
	}
	rel := list[c.rnd.IntN(len(list))]
	path := filepath.Join(c.root, filepath.FromSlash(rel))
	lock := rpcproto.LocksAcquireParams{WorkspaceID: c.ws, Paths: []string{path}}
	if err := c.a.call(ctx, rpcproto.MethodLocksAcquire, lock, nil); err != nil {
		return err
	}
	release := rpcproto.LocksReleaseParams{WorkspaceID: c.ws, Paths: []string{path}}
	if !change {
		return c.a.call(ctx, rpcproto.MethodLocksRelease, release, nil)
	}
	if err := overwrite(path, c.rnd.Uint64()); err != nil {
		return err
	}
	return c.commit(ctx, path)
}

// add commits a new asset. A repository with limit assets or more gets it in
// place of an old one: a run of 48 hours must not fill the disk.
func (c *soakClient) add(ctx context.Context, limit int) error {
	if err := c.sync(ctx); err != nil {
		return err
	}
	list, err := genproject.Assets(c.root, 0)
	if err != nil {
		return err
	}
	var paths []string
	if len(list) >= limit {
		victim := filepath.Join(c.root, filepath.FromSlash(list[c.rnd.IntN(len(list))]))
		lock := rpcproto.LocksAcquireParams{WorkspaceID: c.ws, Paths: []string{victim}}
		if err := c.a.call(ctx, rpcproto.MethodLocksAcquire, lock, nil); err != nil {
			return err
		}
		if err := os.Remove(victim); err != nil {
			return err
		}
		paths = append(paths, victim)
	}
	path, err := c.newAsset()
	if err != nil {
		return err
	}
	return c.commit(ctx, append(paths, path)...)
}

// overwrite changes some bytes of a locked, and so writable, file.
func overwrite(path string, n uint64) error {
	b, err := os.ReadFile(path) //nolint:gosec // G304: a file of a test working copy
	if err != nil {
		return err
	}
	var add [8]byte
	binary.LittleEndian.PutUint64(add[:], n)
	copy(b, add[:])
	return os.WriteFile(path, b, 0o644) //nolint:gosec // G306: the same
}

// stop shuts the agent of the client down; a hung one is killed.
func (c *soakClient) stop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startWait)
	defer cancel()
	if c.a != nil {
		_ = c.a.call(ctx, rpcproto.MethodAgentShutdown, nil, nil) // the process is waited for below
		c.a.close()
	}
	select {
	case <-c.done:
	case <-ctx.Done():
		_ = c.proc.Process.Kill() // the process this command started
		<-c.done
	}
}
