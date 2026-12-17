package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"avcs/internal/agent/serverclient"
	"avcs/pkg/api"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/frames"
	"avcs/pkg/core/hash"
)

// Limits of a download (04 §6.2 step 3).
const (
	manifestBatch = 500
	smallChunk    = 1 << 20  // stored bytes: smaller chunks are fetched in batches
	batchBytes    = 32 << 20 // of one batch-download
	batchHashes   = 4096
	// bufferBytes bounds the chunks that are fetched and not yet written.
	bufferBytes  = 96 << 20
	chunkTimeout = 5 * time.Minute
)

var errBadContent = errors.New("the content does not match its hash")

// wanted is a file to fetch.
type wanted struct {
	blob hash.Hash
	size int64
}

// fetchJob is one request for chunks: a batch of small ones, or a large one.
type fetchJob struct {
	chunks []api.ManifestChunk
	batch  bool
	raw    int64 // sum of the uncompressed sizes
	refs   int   // how many places of the files still wait for it

	done chan struct{}
	data map[hash.Hash][]byte // verified chunks; a bad one is missing
	err  error
}

type chunkRef struct {
	job  *fetchJob
	hash hash.Hash
}

type downloader struct {
	c        *serverclient.Client
	repoPath string
	tmpDir   string
	parallel int
}

// run fetches the files and calls done for each of them, in their order: with
// a temporary file that holds exactly the content of the blob, or with the
// error of this file. An error of run is a failure of the whole download. The
// temporary file is removed after done unless done has moved it away.
func (d *downloader) run(ctx context.Context, files []wanted, done func(i int, tmp string, err error)) error {
	if len(files) == 0 {
		return nil
	}
	manifests, err := d.manifests(ctx, files)
	if err != nil {
		return err
	}
	jobs, refs := planJobs(files, manifests)

	ctx, cancel := context.WithCancel(ctx)
	budget := newBudget(bufferBytes)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		budget.close()
		wg.Wait()
	}()
	wg.Go(func() {
		slots := make(chan struct{}, max(d.parallel, 1))
		for _, j := range jobs {
			if !budget.acquire(j.raw) {
				return
			}
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			wg.Go(func() {
				defer func() { <-slots }()
				j.data, j.err = d.fetch(ctx, j)
				close(j.done)
			})
		}
	})

	for i, f := range files {
		tmp, ferr, err := d.assemble(ctx, f, refs[i], budget)
		if err != nil {
			return err
		}
		done(i, tmp, ferr)
		if tmp != "" {
			_ = os.Remove(tmp) // gone already when it was installed
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

// assemble writes one file strictly in the order of its chunks. ferr is the
// failure of this file only, err of the download.
func (d *downloader) assemble(ctx context.Context, f wanted, refs []chunkRef, budget *budget) (tmp string, ferr, err error) {
	if err := os.MkdirAll(d.tmpDir, 0o750); err != nil {
		return "", nil, fmt.Errorf("create the temporary folder: %w", err)
	}
	tmp = filepath.Join(d.tmpDir, uuid.NewString())
	out, ferr := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a random name in .avcs\tmp
	h := hash.NewHasher()
	var size int64
	for _, ref := range refs {
		select {
		case <-ref.job.done:
		case <-ctx.Done():
			err = ctx.Err()
		}
		if err == nil {
			err = ref.job.err
		}
		if err != nil {
			break
		}
		data, ok := ref.job.data[ref.hash]
		switch {
		case !ok:
			ferr = errors.Join(ferr, errBadContent)
		case ferr == nil:
			_, _ = h.Write(data) // a hasher never fails
			size += int64(len(data))
			_, ferr = out.Write(data)
		}
		if ref.job.refs--; ref.job.refs == 0 {
			budget.release(ref.job.raw)
			ref.job.data = nil
		}
	}
	if out != nil {
		// The data must be on the disk before the rename is: after a loss of
		// power NTFS keeps a logged rename, maybe with zeros for content, and a
		// scan that trusts the size and the mtime would not notice (04 §6.2 step 3.4).
		if err == nil && ferr == nil {
			ferr = out.Sync()
		}
		if cerr := out.Close(); cerr != nil && ferr == nil {
			ferr = cerr
		}
	}
	if err == nil && ferr == nil && (size != f.size || h.Sum() != f.blob) {
		ferr = errBadContent
	}
	if err != nil {
		_ = os.Remove(tmp) // the download is over
		return "", nil, err
	}
	return tmp, ferr, nil
}

// planJobs groups the chunks into requests in the order in which the files need them.
func planJobs(files []wanted, manifests map[hash.Hash]api.Manifest) (jobs []*fetchJob, refs [][]chunkRef) {
	refs = make([][]chunkRef, len(files))
	var open *fetchJob // the batch that is being filled
	var stored int64
	var have map[hash.Hash]bool
	add := func(batch bool) *fetchJob {
		j := &fetchJob{batch: batch, done: make(chan struct{})}
		jobs = append(jobs, j)
		return j
	}
	for i, f := range files {
		for _, c := range manifests[f.blob].Chunks {
			var j *fetchJob
			switch {
			case c.StoredSize > smallChunk:
				open = nil // the jobs stay in the order of the files
				j = add(false)
				j.chunks, j.raw = []api.ManifestChunk{c}, c.Size
			case open != nil && have[c.Hash]:
				j = open
			default:
				if open == nil || stored+c.StoredSize > batchBytes || open.raw+c.Size > batchBytes || len(open.chunks) == batchHashes {
					open, stored, have = add(true), 0, map[hash.Hash]bool{}
				}
				j = open
				j.chunks = append(j.chunks, c)
				j.raw += c.Size
				stored += c.StoredSize
				have[c.Hash] = true
			}
			j.refs++
			refs[i] = append(refs[i], chunkRef{job: j, hash: c.Hash})
		}
	}
	return jobs, refs
}

func (d *downloader) manifests(ctx context.Context, files []wanted) (map[hash.Hash]api.Manifest, error) {
	seen := map[hash.Hash]bool{}
	var blobs []hash.Hash
	for _, f := range files {
		if !seen[f.blob] {
			seen[f.blob] = true
			blobs = append(blobs, f.blob)
		}
	}
	out := make(map[hash.Hash]api.Manifest, len(blobs))
	for len(blobs) > 0 {
		n := min(len(blobs), manifestBatch)
		var res api.ManifestsResponse
		if err := d.c.JSON(ctx, serverclient.Request{
			Method: http.MethodPost, Path: d.repoPath + "/blobs/manifests",
			Body: api.HashesRequest{Hashes: blobs[:n]}, Idempotent: true,
		}, &res); err != nil {
			return nil, err
		}
		for _, m := range res.Manifests {
			out[m.Hash] = m
		}
		for _, b := range blobs[:n] {
			if _, ok := out[b]; !ok {
				return nil, fmt.Errorf("the server sent no manifest of %s", b)
			}
		}
		blobs = blobs[n:]
	}
	return out, nil
}

// fetch gets the chunks of a job and checks each of them (02 §10).
func (d *downloader) fetch(ctx context.Context, j *fetchJob) (map[hash.Hash][]byte, error) {
	out := make(map[hash.Hash][]byte, len(j.chunks))
	keep := func(h hash.Hash, stored []byte, code, size int) {
		raw, err := compress.Decode(stored, code, size)
		if err == nil && hash.Sum(raw) == h {
			// Decode may return its input, which is reused for the next frame.
			out[h] = append([]byte(nil), raw...)
		}
	}
	if !j.batch {
		c := j.chunks[0]
		body, err := d.c.Bytes(ctx, serverclient.Request{
			Method: http.MethodGet, Path: d.repoPath + "/chunks/" + c.Hash.String(), Timeout: chunkTimeout,
		})
		if err != nil {
			return nil, err
		}
		keep(c.Hash, body, c.Compression, int(c.Size))
		return out, nil
	}
	req := api.HashesRequest{Hashes: make(api.List[hash.Hash], len(j.chunks))}
	for i, c := range j.chunks {
		req.Hashes[i] = c.Hash
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encode the hashes: %w", err)
	}
	body, err := d.c.Bytes(ctx, serverclient.Request{
		Method: http.MethodPost, Path: d.repoPath + "/chunks/batch-download", Raw: raw, Idempotent: true, Timeout: chunkTimeout,
	})
	if err != nil {
		return nil, err
	}
	r := frames.NewReader(bytes.NewReader(body))
	for range j.chunks {
		f, err := r.Next()
		if err != nil {
			return nil, fmt.Errorf("read the chunks: %w", err)
		}
		keep(f.Hash, f.Data, f.Compression, f.RawSize)
	}
	return out, nil
}

// budget bounds the bytes that are held at once.
type budget struct {
	mu     sync.Mutex
	cond   *sync.Cond
	free   int64
	total  int64
	closed bool
}

func newBudget(total int64) *budget {
	b := &budget{free: total, total: total}
	b.cond = sync.NewCond(&b.mu)
	return b
}

// acquire waits for n bytes; false means that the download is over. A
// request larger than the whole budget waits until everything is free.
func (b *budget) acquire(n int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for !b.closed && b.free < min(n, b.total) {
		b.cond.Wait()
	}
	b.free -= n
	return !b.closed
}

func (b *budget) release(n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.free += n
	b.cond.Broadcast()
}

func (b *budget) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	b.cond.Broadcast()
}
