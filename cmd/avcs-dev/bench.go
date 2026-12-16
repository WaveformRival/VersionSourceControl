package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"avcs/internal/genproject"
	"avcs/pkg/brand"
	"avcs/pkg/rpcproto"
)

// report is what every bench prints (08 §6.3).
type report struct {
	Bench   string             `json:"bench"`
	Metrics map[string]float64 `json:"metrics"`
}

type benchOptions struct {
	ws, server, repo, branch, dir, agentExe string
	runs, mutate                            int
	percent                                 float64
	seed                                    uint64
}

func benchCmd(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errUsage
	}
	o := benchOptions{}
	name := args[0]
	var run func(context.Context, *agent, benchOptions) (map[string]float64, error)
	required := []string{"ws"}
	switch name {
	case "clone":
		run, required = benchClone, []string{"server", "repo", "dir"}
	case "commit":
		run = benchCommit
	case "status":
		run = benchStatus
	case "sync":
		run = benchSync
	case "lock":
		run = benchLock
	default:
		return errUsage
	}
	err := flags(e, args[1:], func(f *flag.FlagSet) {
		f.StringVar(&o.ws, "ws", "", "workspace id")
		f.StringVar(&o.server, "server", "", "server URL")
		f.StringVar(&o.repo, "repo", "", "repository")
		f.StringVar(&o.branch, "branch", "main", "branch")
		f.StringVar(&o.dir, "dir", "", "folder of the new working copy")
		f.StringVar(&o.agentExe, "agent", "", "avcs-agent.exe to restart the agent with")
		f.IntVar(&o.runs, "runs", 0, "repetitions")
		f.IntVar(&o.mutate, "mutate", 0, "small files to change before the commit")
		f.Float64Var(&o.percent, "percent", 1, "percent of each changed file")
		f.Uint64Var(&o.seed, "seed", uint64(time.Now().UnixNano()), "seed of the changes") //nolint:gosec // G115: any number will do
	}, required...)
	if err != nil {
		return err
	}
	a, err := connectUser(ctx)
	if err != nil {
		return err
	}
	defer a.close()
	metrics, err := run(ctx, a, o)
	if err != nil {
		return err
	}
	return printJSON(e.out, report{Bench: name, Metrics: metrics})
}

func seconds(since time.Time) float64 { return time.Since(since).Seconds() }

// speed is in megabytes (10^6) per second.
func speed(bytes int64, secs float64) float64 {
	if secs <= 0 {
		return 0
	}
	return float64(bytes) / 1e6 / secs
}

func p95(list []float64) float64 {
	slices.Sort(list)
	return list[max(int(math.Ceil(0.95*float64(len(list))))-1, 0)]
}

func (a *agent) info(ctx context.Context, ws string) (rpcproto.WorkspaceInfo, error) {
	var info rpcproto.WorkspaceInfo
	err := a.call(ctx, rpcproto.MethodWorkspaceInfo, rpcproto.WorkspaceIDParams{WorkspaceID: ws}, &info)
	return info, err
}

// workspaceFiles counts the files of a working copy and their bytes.
func workspaceFiles(root string) (files int, bytes int64, err error) {
	err = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == brand.WorkspaceDir {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files, bytes = files+1, bytes+info.Size()
		return nil
	})
	return files, bytes, err
}

func benchClone(ctx context.Context, a *agent, o benchOptions) (map[string]float64, error) {
	root, err := filepath.Abs(o.dir)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	var res rpcproto.WorkspaceCreateResult
	err = a.call(ctx, rpcproto.MethodWorkspaceCreate, rpcproto.WorkspaceCreateParams{
		ServerURL: o.server, Repo: o.repo, Branch: o.branch, RootPath: root,
		Name: filepath.Base(root), Mode: rpcproto.ModeClone, OpID: opID(),
	}, &res)
	if err != nil {
		return nil, err
	}
	secs := seconds(started)
	files, size, err := workspaceFiles(root)
	if err != nil {
		return nil, err
	}
	return map[string]float64{"seconds": secs, "files": float64(files), "bytes": float64(size), "mb_per_second": speed(size, secs)}, nil
}

// benchCommit commits everything that is changed. After workspace.create with
// adopt it is the first commit of a project.
func benchCommit(ctx context.Context, a *agent, o benchOptions) (map[string]float64, error) {
	info, err := a.info(ctx, o.ws)
	if err != nil {
		return nil, err
	}
	if o.mutate > 0 {
		changed, err := genproject.Mutate(ctx, info.RootPath, genproject.MutateOptions{
			Files: o.mutate, Percent: o.percent, Seed: o.seed, MaxSize: 64 << 10,
		})
		if err != nil {
			return nil, err
		}
		// What the watcher has not reported yet is read now, outside of the measure.
		p := rpcproto.WorkspaceRefreshParams{WorkspaceID: o.ws, Paths: changed, OpID: opID()}
		if err := a.call(ctx, rpcproto.MethodWorkspaceRefresh, p, nil); err != nil {
			return nil, err
		}
	}
	// The number of the changes is taken from the description of the working
	// copy: the list itself of a large first commit is far too long.
	if info, err = a.info(ctx, o.ws); err != nil {
		return nil, err
	}
	if info.ChangeCount == 0 {
		return nil, errors.New("there is nothing to commit")
	}
	started := time.Now()
	var res rpcproto.CommitResult
	err = a.call(ctx, rpcproto.MethodCommitCreate, rpcproto.CommitParams{
		WorkspaceID: o.ws, Paths: []string{info.RootPath}, Message: "bench", OpID: opID(),
	}, &res)
	if err != nil {
		return nil, err
	}
	secs := seconds(started)
	total := res.UploadedBytes + res.DedupBytes
	return map[string]float64{
		"seconds": secs, "files": float64(info.ChangeCount), "uploaded_bytes": float64(res.UploadedBytes),
		"dedup_bytes": float64(res.DedupBytes), "mb_per_second": speed(total, secs),
	}, nil
}

func benchSync(ctx context.Context, a *agent, o benchOptions) (map[string]float64, error) {
	started := time.Now()
	var res rpcproto.SyncResult
	if err := a.call(ctx, rpcproto.MethodSyncRun, rpcproto.SyncParams{WorkspaceID: o.ws, OpID: opID()}, &res); err != nil {
		return nil, err
	}
	secs := seconds(started)
	return map[string]float64{
		"seconds": secs, "downloaded": float64(res.Downloaded), "deleted": float64(res.Deleted), "bytes": float64(res.Bytes),
		"conflicts": float64(len(res.Conflicts)), "failed": float64(len(res.Failed)), "mb_per_second": speed(res.Bytes, secs),
	}, nil
}

// asked is how many paths one status.get of the bench asks for.
const asked = 1000

func benchStatus(ctx context.Context, a *agent, o benchOptions) (map[string]float64, error) {
	runs := o.runs
	if runs <= 0 {
		runs = 20
	}
	info, err := a.info(ctx, o.ws)
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	if o.agentExe != "" {
		if a, err = restart(ctx, a, o, out); err != nil {
			return nil, err
		}
		defer a.close()
	}

	started := time.Now()
	refresh := rpcproto.WorkspaceRefreshParams{WorkspaceID: o.ws, OpID: opID()}
	if err := a.call(ctx, rpcproto.MethodWorkspaceRefresh, refresh, nil); err != nil {
		return nil, err
	}
	out["rescan_seconds"] = seconds(started)

	assets, err := genproject.Assets(info.RootPath, 0)
	if err != nil {
		return nil, err
	}
	step := max(len(assets)/asked, 1)
	var paths []string
	for i := 0; i < len(assets) && len(paths) < asked; i += step {
		paths = append(paths, filepath.Join(info.RootPath, filepath.FromSlash(assets[i])))
	}
	measure := func(p rpcproto.StatusParams) (float64, error) {
		times := make([]float64, 0, runs)
		for range runs {
			started := time.Now()
			var res rpcproto.StatusResult
			if err := a.call(ctx, rpcproto.MethodStatusGet, p, &res); err != nil {
				return 0, err
			}
			times = append(times, float64(time.Since(started).Microseconds())/1000)
		}
		return p95(times), nil
	}
	out["status_paths"] = float64(len(paths))
	if len(paths) > 0 {
		if out["status_paths_p95_ms"], err = measure(rpcproto.StatusParams{WorkspaceID: o.ws, Paths: paths}); err != nil {
			return nil, err
		}
	}
	whole := rpcproto.StatusParams{WorkspaceID: o.ws, Paths: []string{info.RootPath}, OnlyInteresting: true}
	if out["status_interesting_p95_ms"], err = measure(whole); err != nil {
		return nil, err
	}
	if rss, err := workingSet(a.pid); err == nil {
		out["agent_working_set_mb"] = float64(rss) / (1 << 20)
	}
	return out, nil
}

// restart stops the agent, starts the given one and measures the scan it makes
// at its start. The new agent keeps running after the command.
func restart(ctx context.Context, a *agent, o benchOptions, out map[string]float64) (*agent, error) {
	if err := a.call(ctx, rpcproto.MethodAgentShutdown, nil, nil); err != nil {
		return nil, err
	}
	a.close()
	if err := waitGone(ctx, a.pid); err != nil {
		return nil, err
	}
	started := time.Now()
	cmd := exec.Command(o.agentExe) //nolint:gosec,noctx // G204: the developer names the agent; it must outlive the command
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", o.agentExe, err)
	}
	go func() { _ = cmd.Wait() }() // the agent outlives the bench; this only reaps it
	b, err := dialRetry(ctx, "")
	if err != nil {
		return nil, err
	}
	if err := b.waitScan(ctx, o.ws, started); err != nil {
		b.close()
		return nil, err
	}
	out["restart_scan_seconds"] = seconds(started)
	return b, nil
}

// waitScan waits for a full scan that ended after since.
func (a *agent) waitScan(ctx context.Context, ws string, since time.Time) error {
	for {
		info, err := a.info(ctx, ws)
		if err != nil {
			return err
		}
		if info.LastScanAt != nil && info.LastScanAt.After(since) && info.ScanState == rpcproto.ScanIdle {
			return nil
		}
		if err := pause(ctx, 100*time.Millisecond); err != nil {
			return err
		}
	}
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

const startWait = 15 * time.Second

// dialRetry connects to an agent that is starting; "" is the pipe of the user.
func dialRetry(ctx context.Context, pipe string) (*agent, error) {
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	for {
		var a *agent
		var err error
		if pipe == "" {
			name := os.Getenv(rpcproto.EnvPipeName)
			if name == "" {
				a, err = connectUser(ctx)
			} else {
				a, err = connect(ctx, name)
			}
		} else {
			a, err = connect(ctx, pipe)
		}
		if err == nil {
			return a, nil
		}
		if perr := pause(ctx, 100*time.Millisecond); perr != nil {
			return nil, fmt.Errorf("the agent did not start: %w", err)
		}
	}
}

func benchLock(ctx context.Context, a *agent, o benchOptions) (map[string]float64, error) {
	runs := o.runs
	if runs <= 0 {
		runs = 50
	}
	info, err := a.info(ctx, o.ws)
	if err != nil {
		return nil, err
	}
	assets, err := genproject.Assets(info.RootPath, 0)
	if err != nil {
		return nil, err
	}
	// The first asset that is unchanged and lockable is locked and released.
	var path string
	for _, rel := range assets {
		full := filepath.Join(info.RootPath, filepath.FromSlash(rel))
		var st rpcproto.StatusResult
		if err := a.call(ctx, rpcproto.MethodStatusGet, rpcproto.StatusParams{WorkspaceID: o.ws, Paths: []string{full}}, &st); err != nil {
			return nil, err
		}
		if len(st.Files) == 1 && st.Files[0].Tracked && st.Files[0].Lockable && st.Files[0].Lock == nil &&
			st.Files[0].Local == rpcproto.LocalUnchanged && st.Files[0].Remote == rpcproto.RemoteCurrent {
			path = full
			break
		}
	}
	if path == "" {
		return nil, errors.New("no unchanged lockable asset to lock")
	}
	times := make([]float64, 0, runs)
	for range runs {
		started := time.Now()
		p := rpcproto.LocksAcquireParams{WorkspaceID: o.ws, Paths: []string{path}}
		if err := a.call(ctx, rpcproto.MethodLocksAcquire, p, nil); err != nil {
			return nil, err
		}
		times = append(times, float64(time.Since(started).Microseconds())/1000)
		r := rpcproto.LocksReleaseParams{WorkspaceID: o.ws, Paths: []string{path}}
		if err := a.call(ctx, rpcproto.MethodLocksRelease, r, nil); err != nil {
			return nil, err
		}
	}
	return map[string]float64{"runs": float64(runs), "acquire_p95_ms": p95(times)}, nil
}
