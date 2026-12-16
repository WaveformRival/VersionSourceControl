package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/testhooks"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/chunker"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/frames"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

// The sizes of 04 §6.3 step 6.
const (
	// largeFile: files above it are read twice instead of being held in memory.
	largeFile = 64 << 20
	// groupBytes and groupFiles limit the small files that are uploaded together.
	// Two groups are in memory at once: one is sent while the next one is read.
	groupBytes = 32 << 20
	groupFiles = 1000
	// readers is how many small files are read at once.
	readers = 8
	// singleChunk: chunks with more stored bytes are sent one by one.
	singleChunk = 1 << 20
	uploadBatch = 16 << 20
	hashesMax   = 10_000
	readTries   = 3
	chunkTime   = 5 * time.Minute
)

// upFile is a file whose content the commit needs on the server.
type upFile struct {
	path, abs string
	blob      hash.Hash // updated when the file changed since it was scanned
	size      int64
	tries     int
}

// compressedExt are the formats whose chunks are sent as they are (02 §4):
// compressing them again only costs time.
var compressedExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".mp4": true, ".mov": true, ".mkv": true, ".avi": true,
	".zip": true, ".7z": true, ".rar": true, ".gz": true, ".mp3": true, ".ogg": true, ".flac": true,
}

func compressedAlready(p string) bool { return compressedExt[strings.ToLower(path.Ext(p))] }

// fileChunk is a chunk of a file.
type fileChunk struct {
	hash         hash.Hash
	offset, size int64
}

type uploader struct {
	c        *serverclient.Client
	repoPath string
	parallel int
	progress func(rpcproto.Progress)

	files, filesDone  int
	bytes, bytesDone  int64
	mu                sync.Mutex
	sentRaw, sentWire int64
}

func (u *uploader) report(path string, files int, size int64) {
	u.filesDone += files
	u.bytesDone += size
	u.progress(rpcproto.Progress{Stage: "upload", Message: "Отправка: " + path,
		FilesDone: u.filesDone, FilesTotal: u.files, BytesDone: u.bytesDone, BytesTotal: u.bytes})
}

// run uploads the files; those the server has are not read. It returns the
// size of the content that did not have to be sent.
func (u *uploader) run(ctx context.Context, files []*upFile) (dedup int64, err error) {
	hashes := make([]hash.Hash, 0, len(files))
	for _, f := range files {
		hashes = append(hashes, f.blob)
	}
	missing, err := u.missing(ctx, "/blobs/missing", hashes)
	if err != nil {
		return 0, err
	}
	var small, large []*upFile
	for _, f := range files {
		switch {
		case !missing[f.blob]:
			dedup += f.size
			continue
		case f.size > largeFile:
			large = append(large, f)
		default:
			small = append(small, f)
		}
		u.files++
		u.bytes += f.size
	}

	read, err := u.groups(ctx, small) // the size of what was uploaded, as it turned out
	if err != nil {
		return 0, err
	}
	for _, f := range large {
		size := f.size
		if err := u.retryMissing(ctx, func() error { return u.large(ctx, f) }); err != nil {
			return 0, err
		}
		read += f.size
		u.report(f.path, 1, size)
	}
	// The blobs the server had, and the chunks it had of the others.
	return dedup + max(read-u.sentRaw, 0), nil
}

// retryMissing repeats an upload once when the server lost a chunk between the
// check and the registration (04 §6.3 step 6.4).
func (u *uploader) retryMissing(ctx context.Context, upload func() error) error {
	err := upload()
	if rpcproto.IsCode(err, string(apierr.ChunkMissing)) && ctx.Err() == nil {
		err = upload()
	}
	return err
}

// missing asks which of the hashes the server does not have.
func (u *uploader) missing(ctx context.Context, what string, hashes []hash.Hash) (map[hash.Hash]bool, error) {
	out := map[hash.Hash]bool{}
	for part := range slices.Chunk(hashes, hashesMax) {
		var res api.MissingResponse
		if err := u.c.JSON(ctx, serverclient.Request{
			Method: http.MethodPost, Path: u.repoPath + what, Body: api.HashesRequest{Hashes: part}, Idempotent: true,
		}, &res); err != nil {
			return nil, err
		}
		for _, h := range res.Missing {
			out[h] = true
		}
	}
	return out, nil
}

// errReadAgain: the file changed while it was uploaded.
var errReadAgain = errors.New("the file changed")

// split reads a file and cuts it into chunks. A file that is not the expected
// content any more is read again, readTries times in all.
func (u *uploader) split(ctx context.Context, f *upFile, open func() (io.ReadCloser, error),
	chunk func(c chunker.Chunk, data []byte) error,
) error {
	if testhooks.BeforeUploadRead != nil {
		testhooks.BeforeUploadRead(f.abs)
	}
	r, err := open()
	if err != nil {
		return u.readError(f, err)
	}
	blob, size, err := chunker.Split(ctx, r, chunk)
	if cerr := r.Close(); cerr != nil && err == nil {
		err = cerr
	}
	if err != nil {
		return u.readError(f, err)
	}
	if blob == f.blob {
		return nil
	}
	f.blob, f.size = blob, size
	return u.changed(f)
}

func (u *uploader) changed(f *upFile) error {
	if f.tries++; f.tries >= readTries {
		return rpcproto.NewError(rpcproto.CodeFileChangedDuringSend, "Файл меняется во время отправки: "+f.path).
			WithDetails(map[string]any{"paths": []string{f.path}})
	}
	return errReadAgain
}

// readError names the file in a failure to read it; the answers of the server
// that come through the chunk callback pass as they are.
func (u *uploader) readError(f *upFile, err error) error {
	var answer *rpcproto.Error
	details := map[string]any{"paths": []string{f.path}}
	switch {
	case errors.As(err, &answer), errors.Is(err, errReadAgain),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return rpcproto.NewError(rpcproto.CodeFileChangedDuringSend, "Файл удалён во время отправки: "+f.path).WithDetails(details)
	case inUse(err):
		return rpcproto.NewError(rpcproto.CodeFileInUse, "Файл занят другой программой: "+f.path).WithDetails(details)
	}
	return fmt.Errorf("read %s: %w", f.path, err)
}

// group is the small files that are uploaded together, read into memory.
type group struct {
	files  []*upFile
	size   int64 // as the files were scanned
	chunks map[hash.Hash][]byte
	asIs   map[hash.Hash]bool
	hashes []hash.Hash // of chunks, in the order of the files
	blobs  []api.Blob
	err    error // of the reading
}

// groups uploads the small files, group after group: while one is sent, the
// next one is read. It returns the size of the content of the files.
func (u *uploader) groups(ctx context.Context, files []*upFile) (read int64, err error) {
	ctx, cancel := context.WithCancel(ctx)
	ready := make(chan *group)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(ready)
		for len(files) > 0 {
			n, size := 0, int64(0)
			for n < len(files) && n < groupFiles && (n == 0 || size+files[n].size <= groupBytes) {
				size += files[n].size
				n++
			}
			g := u.read(ctx, files[:n])
			g.size = size
			files = files[n:]
			select {
			case ready <- g:
			case <-ctx.Done():
				return
			}
			if g.err != nil {
				return
			}
		}
	}()
	defer func() { // the reader ends before the caller goes on
		cancel()
		<-done
	}()

	for g := range ready {
		if g.err != nil {
			return read, g.err
		}
		current := g
		if err := u.retryMissing(ctx, func() error {
			if current == nil { // the server lost a chunk: read the group again
				if current = u.read(ctx, g.files); current.err != nil {
					return current.err
				}
			}
			err := u.send(ctx, current)
			current = nil
			return err
		}); err != nil {
			return read, err
		}
		for _, f := range g.files {
			read += f.size
		}
		u.report(g.files[len(g.files)-1].path, len(g.files), g.size)
	}
	return read, ctx.Err()
}

// readFile is the content of one file and its chunks.
type readFile struct {
	data []byte
	list []fileChunk
	err  error
}

func (u *uploader) readOne(ctx context.Context, f *upFile) (out readFile) {
	for {
		out.list = out.list[:0]
		err := u.split(ctx, f, func() (io.ReadCloser, error) {
			b, err := os.ReadFile(f.abs) //nolint:gosec // G304: a file of the working copy
			out.data = b
			return io.NopCloser(bytes.NewReader(b)), err
		}, func(c chunker.Chunk, _ []byte) error {
			out.list = append(out.list, fileChunk{hash: c.Hash, offset: c.Offset, size: c.Size})
			return nil
		})
		if !errors.Is(err, errReadAgain) {
			out.err = err
			return out
		}
	}
}

// read reads and cuts the files of a group, several at a time. The first
// failure in the order of the files is the one of the group.
func (u *uploader) read(ctx context.Context, files []*upFile) *group {
	g := &group{files: files, chunks: map[hash.Hash][]byte{}, asIs: map[hash.Hash]bool{}}
	out := make([]readFile, len(files))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(readers, len(files)) {
		wg.Go(func() {
			for i := range next {
				out[i] = u.readOne(ctx, files[i])
			}
		})
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()

	seen := map[hash.Hash]bool{} // of blobs
	for i, f := range files {
		if out[i].err != nil {
			g.err = out[i].err
			return g
		}
		blob := api.Blob{Hash: f.blob, Size: f.size, Chunks: api.List[api.BlobChunk]{}}
		for _, c := range out[i].list {
			blob.Chunks = append(blob.Chunks, api.BlobChunk{Hash: c.hash, Size: c.size})
			if _, ok := g.chunks[c.hash]; !ok {
				g.chunks[c.hash] = out[i].data[c.offset : c.offset+c.size]
				g.hashes = append(g.hashes, c.hash)
				g.asIs[c.hash] = compressedAlready(f.path)
			}
		}
		if !seen[f.blob] {
			seen[f.blob] = true
			g.blobs = append(g.blobs, blob)
		}
	}
	return g
}

// send uploads a group that was read: its chunks are asked about at once and
// its blobs registered in one request.
func (u *uploader) send(ctx context.Context, g *group) error {
	missing, err := u.missing(ctx, "/chunks/missing", g.hashes)
	if err != nil {
		return err
	}
	s := u.sender(ctx)
	for _, h := range g.hashes {
		if missing[h] {
			if err := s.add(h, g.chunks[h], g.asIs[h]); err != nil {
				break // the first error is returned by wait
			}
		}
	}
	if err := s.wait(); err != nil {
		return err
	}
	return u.register(ctx, api.RegisterBlobsRequest{Blobs: g.blobs}, 0)
}

// large uploads one file in two passes: the first one for the hashes, the
// second one sends the chunks the server lacks.
func (u *uploader) large(ctx context.Context, f *upFile) error {
	open := func() (io.ReadCloser, error) {
		return os.Open(f.abs) //nolint:gosec // G304: a file of the working copy
	}
	for {
		var list []fileChunk
		err := u.split(ctx, f, open, func(c chunker.Chunk, _ []byte) error {
			list = append(list, fileChunk{hash: c.Hash, offset: c.Offset, size: c.Size})
			return nil
		})
		if errors.Is(err, errReadAgain) {
			continue
		}
		if err != nil {
			return err
		}
		hashes := make([]hash.Hash, len(list))
		for i, c := range list {
			hashes[i] = c.hash
		}
		missing, err := u.missing(ctx, "/chunks/missing", hashes)
		if err != nil {
			return err
		}

		s := u.sender(ctx)
		n := 0
		err = u.split(ctx, f, open, func(c chunker.Chunk, data []byte) error {
			if n >= len(list) || list[n].hash != c.Hash {
				return errReadAgain
			}
			n++
			u.progress(rpcproto.Progress{Stage: "upload", Message: "Отправка: " + f.path, FilesDone: u.filesDone,
				FilesTotal: u.files, BytesDone: u.bytesDone + c.Offset + c.Size, BytesTotal: u.bytes})
			if !missing[c.Hash] {
				return nil
			}
			delete(missing, c.Hash) // once is enough
			return s.add(c.Hash, bytes.Clone(data), compressedAlready(f.path))
		})
		if werr := s.wait(); werr != nil {
			return werr
		}
		if errors.Is(err, errReadAgain) {
			// split counted the try when it read the whole file.
			if n < len(list) {
				if err := u.changed(f); !errors.Is(err, errReadAgain) {
					return err
				}
			}
			continue
		}
		if err != nil {
			return err
		}

		blob := api.Blob{Hash: f.blob, Size: f.size, Chunks: make(api.List[api.BlobChunk], len(list))}
		for i, c := range list {
			blob.Chunks[i] = api.BlobChunk{Hash: c.hash, Size: c.size}
		}
		timeout := time.Minute + time.Duration(f.size/(50<<20))*time.Second
		return u.register(ctx, api.RegisterBlobsRequest{Blobs: api.List[api.Blob]{blob}}, timeout)
	}
}

func (u *uploader) register(ctx context.Context, req api.RegisterBlobsRequest, timeout time.Duration) error {
	return u.c.JSON(ctx, serverclient.Request{
		Method: http.MethodPost, Path: u.repoPath + "/blobs", Body: req, Idempotent: true, Timeout: timeout,
	}, nil)
}

// sender sends chunks, at most parallel requests at a time. add is called from
// one goroutine; wait sends the rest and ends the sender.
type sender struct {
	u      *uploader
	ctx    context.Context
	cancel context.CancelFunc
	slots  chan struct{}
	wg     sync.WaitGroup
	once   sync.Once
	err    error

	batch    bytes.Buffer
	frames   *frames.Writer
	batchRaw int64
}

func (u *uploader) sender(ctx context.Context) *sender {
	s := &sender{u: u, slots: make(chan struct{}, max(u.parallel, 1))}
	s.ctx, s.cancel = context.WithCancel(ctx)
	return s
}

func (s *sender) fail(err error) {
	s.once.Do(func() {
		s.err = err
		s.cancel()
	})
}

// start runs a request when there is room for it.
func (s *sender) start(raw, wire int64, req serverclient.Request) error {
	select {
	case s.slots <- struct{}{}:
	case <-s.ctx.Done():
		s.fail(s.ctx.Err())
		return s.ctx.Err()
	}
	s.wg.Go(func() {
		defer func() { <-s.slots }()
		if err := s.u.c.JSON(s.ctx, req, nil); err != nil {
			s.fail(err)
			return
		}
		s.u.mu.Lock()
		defer s.u.mu.Unlock()
		s.u.sentRaw += raw
		s.u.sentWire += wire
	})
	return nil
}

// add takes a chunk; data must stay unchanged until wait returns. asIs: no
// compression is tried.
func (s *sender) add(h hash.Hash, data []byte, asIs bool) error {
	stored, code := data, compress.CodeNone
	if !asIs {
		stored, code = compress.Encode(data)
	}
	if len(stored) > singleChunk {
		return s.start(int64(len(data)), int64(len(stored)), serverclient.Request{
			Method: http.MethodPut, Path: s.u.repoPath + "/chunks/" + h.String(), Raw: stored,
			Header: http.Header{
				"Content-Type":        {"application/octet-stream"},
				api.HeaderCompression: {strconv.Itoa(code)},
				api.HeaderRawSize:     {strconv.Itoa(len(data))},
			},
			Idempotent: true, Timeout: chunkTime,
		})
	}
	if s.batch.Len()+frames.HeaderSize+len(stored) > uploadBatch {
		if err := s.send(); err != nil {
			return err
		}
	}
	if s.frames == nil {
		s.frames = frames.NewWriter(&s.batch)
	}
	if err := s.frames.WriteFrame(h, code, len(data), stored); err != nil {
		s.fail(err)
		return err
	}
	s.batchRaw += int64(len(data))
	return nil
}

func (s *sender) send() error {
	if s.batch.Len() == 0 {
		return nil
	}
	body, raw := bytes.Clone(s.batch.Bytes()), s.batchRaw
	s.batch.Reset()
	s.batchRaw = 0
	return s.start(raw, int64(len(body)), serverclient.Request{
		Method: http.MethodPost, Path: s.u.repoPath + "/chunks/batch-upload", Raw: body,
		Header:     http.Header{"Content-Type": {frames.ContentType}},
		Idempotent: true, Timeout: chunkTime,
	})
}

func (s *sender) wait() error {
	if s.ctx.Err() == nil {
		_ = s.send() // its error is kept in s.err
	} else {
		s.fail(s.ctx.Err())
	}
	s.wg.Wait()
	s.cancel()
	return s.err
}
