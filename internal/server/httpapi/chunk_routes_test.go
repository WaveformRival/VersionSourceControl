package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/frames"
	"avcs/pkg/core/hash"
)

const chunkBase = "/api/v1/repos/villa/chunks"

// chunkData makes a chunk of n bytes of a given seed.
func chunkData(seed byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = seed + byte(i*7)
	}
	return b
}

// putChunk uploads a chunk with the headers of 03 §9.
func (e *authEnv) putChunk(t *testing.T, token, path string, code, raw int, body []byte) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, e.ts.URL+path, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, clientHeader)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(api.HeaderCompression, strconv.Itoa(code))
	req.Header.Set(api.HeaderRawSize, strconv.Itoa(raw))
	resp, err := e.ts.Client().Do(req)
	require.NoError(t, err)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return reply{Response: resp, body: data}
}

func (e *authEnv) postFrames(t *testing.T, token, path string, body []byte) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.ts.URL+path, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, clientHeader)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", frames.ContentType)
	resp, err := e.ts.Client().Do(req)
	require.NoError(t, err)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return reply{Response: resp, body: data}
}

func (e *authEnv) chunkRows(t *testing.T, h hash.Hash) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(), `SELECT COUNT(*) FROM chunks WHERE hash = ?`, h[:]).Scan(&n))
	return n
}

// S5: a chunk with a wrong hash, a right one, and a repeat.
func TestChunkPut(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	raw := chunkData(1, 100_000)
	h := hash.Sum(raw)
	stored, code := compress.Encode(raw)

	wrong := hash.Sum([]byte("something else"))
	wantError(t, e.putChunk(t, w, chunkBase+"/"+wrong.String(), code, len(raw), stored), apierr.HashMismatch)
	require.Zero(t, e.chunkRows(t, wrong))

	r := e.putChunk(t, w, chunkBase+"/"+h.String(), code, len(raw), stored)
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	require.JSONEq(t, `{"hash":"`+h.String()+`","created":true}`, string(r.body))

	r = e.putChunk(t, w, chunkBase+"/"+h.String(), code, len(raw), stored)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	require.JSONEq(t, `{"hash":"`+h.String()+`","created":false}`, string(r.body))
	require.Equal(t, 1, e.chunkRows(t, h))

	// The file holds the stored bytes at the path of 02 §5.1.
	var repoUUID string
	require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(), `SELECT uuid FROM repos WHERE name = 'villa'`).Scan(&repoUUID))
	onDisk, err := os.ReadFile(e.chunks.Path(repoUUID, h))
	require.NoError(t, err)
	require.Equal(t, stored, onDisk)
	require.Contains(t, e.chunks.Path(repoUUID, h), h.String()[:2])

	// Bad input and rights.
	p := chunkBase + "/" + h.String()
	wantError(t, e.putChunk(t, w, p, code, len(raw)+1, stored), apierr.ValidationFailed)
	wantError(t, e.putChunk(t, w, p, 2, len(raw), stored), apierr.ValidationFailed)
	wantError(t, e.putChunk(t, w, p, 0, 9<<20, stored), apierr.ValidationFailed)
	wantError(t, e.putChunk(t, w, chunkBase+"/zz", code, len(raw), stored), apierr.ValidationFailed)
	wantError(t, e.putChunk(t, e.tokens["reader"], p, code, len(raw), stored), apierr.Forbidden)
	wantError(t, e.putChunk(t, e.tokens["stranger"], p, code, len(raw), stored), apierr.NotFound)
	wantError(t, e.putChunk(t, w, p, 0, 10, bytes.Repeat([]byte{1}, 10<<20)), apierr.PayloadTooLarge)
	// A repeat of a stored hash with other bytes is still a mismatch.
	wantError(t, e.putChunk(t, w, p, 0, 5, []byte("12345")), apierr.HashMismatch)
}

func TestChunkMissingAndGet(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	raw := chunkData(3, 50_000)
	h := hash.Sum(raw)
	stored, code := compress.Encode(raw)
	require.Equal(t, 201, e.putChunk(t, w, chunkBase+"/"+h.String(), code, len(raw), stored).StatusCode)
	absent := hash.Sum([]byte("absent"))
	other := hash.Sum([]byte("other"))

	r := e.call(t, "POST", chunkBase+"/missing", w, api.HashesRequest{Hashes: []hash.Hash{other, h, absent, other}})
	require.Equal(t, 200, r.StatusCode, string(r.body))
	require.JSONEq(t, `{"missing":["`+other.String()+`","`+absent.String()+`"]}`, string(r.body))
	r = e.call(t, "POST", chunkBase+"/missing", w, api.HashesRequest{Hashes: []hash.Hash{h}})
	require.JSONEq(t, `{"missing":[]}`, string(r.body))
	tooMany := make([]hash.Hash, 10001)
	wantError(t, e.call(t, "POST", chunkBase+"/missing", w, api.HashesRequest{Hashes: tooMany}), apierr.ValidationFailed)
	wantError(t, e.call(t, "POST", chunkBase+"/missing", e.tokens["reader"], api.HashesRequest{}), apierr.Forbidden)

	g := e.call(t, "GET", chunkBase+"/"+h.String(), e.tokens["reader"], nil)
	require.Equal(t, 200, g.StatusCode)
	require.Equal(t, stored, g.body)
	require.Equal(t, strconv.Itoa(code), g.Header.Get(api.HeaderCompression))
	require.Equal(t, strconv.Itoa(len(raw)), g.Header.Get(api.HeaderRawSize))
	require.Equal(t, strconv.Itoa(len(stored)), g.Header.Get("Content-Length"))
	require.Equal(t, `"`+h.String()+`"`, g.Header.Get("ETag"))
	require.Equal(t, "private, max-age=31536000, immutable", g.Header.Get("Cache-Control"))
	back, err := compress.Decode(g.body, code, len(raw))
	require.NoError(t, err)
	require.Equal(t, h, hash.Sum(back))

	wantError(t, e.call(t, "GET", chunkBase+"/"+absent.String(), e.tokens["reader"], nil), apierr.NotFound)
	wantError(t, e.call(t, "GET", chunkBase+"/"+h.String(), e.tokens["stranger"], nil), apierr.NotFound)
}

// frameStream builds n chunks and the stream of their frames.
func frameStream(t *testing.T, seeds []byte) ([]hash.Hash, []byte) {
	t.Helper()
	var (
		buf    bytes.Buffer
		hashes []hash.Hash
	)
	fw := frames.NewWriter(&buf)
	for _, s := range seeds {
		raw := chunkData(s, 5000+int(s))
		h := hash.Sum(raw)
		stored, code := compress.Encode(raw)
		require.NoError(t, fw.WriteFrame(h, code, len(raw), stored))
		hashes = append(hashes, h)
	}
	return hashes, buf.Bytes()
}

// S6: 100 frames, 10 of them already there; a cut frame; a wrong hash.
func TestChunkBatchUpload(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	seeds := make([]byte, 100)
	for i := range seeds {
		seeds[i] = byte(i)
	}
	hashes, stream := frameStream(t, seeds)

	// Ten chunks are uploaded one by one first.
	for i := range 10 {
		raw := chunkData(seeds[i], 5000+int(seeds[i]))
		stored, code := compress.Encode(raw)
		require.Equal(t, 201, e.putChunk(t, w, chunkBase+"/"+hashes[i].String(), code, len(raw), stored).StatusCode)
	}
	r := e.postFrames(t, w, chunkBase+"/batch-upload", stream)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var resp api.BatchUploadResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	require.Equal(t, api.BatchUploadResponse{Created: 90, Existed: 10}, resp)
	for _, h := range hashes {
		require.Equal(t, 1, e.chunkRows(t, h))
	}
	// Repeated: nothing new.
	r = e.postFrames(t, w, chunkBase+"/batch-upload", stream)
	require.JSONEq(t, `{"created":0,"existed":100}`, string(r.body))

	// A cut stream: the frames before the cut stay, the answer is 400.
	newHashes, fresh := frameStream(t, []byte{200, 201, 202})
	wantError(t, e.postFrames(t, w, chunkBase+"/batch-upload", fresh[:len(fresh)-100]), apierr.ValidationFailed)
	require.Equal(t, 1, e.chunkRows(t, newHashes[0]))
	require.Equal(t, 1, e.chunkRows(t, newHashes[1]))
	require.Zero(t, e.chunkRows(t, newHashes[2]))
	// The repeat of the whole stream completes it.
	r = e.postFrames(t, w, chunkBase+"/batch-upload", fresh)
	require.JSONEq(t, `{"created":1,"existed":2}`, string(r.body))

	// A wrong hash in a frame.
	var bad bytes.Buffer
	raw := chunkData(77, 4000)
	require.NoError(t, frames.NewWriter(&bad).WriteFrame(hash.Sum([]byte("lie")), 0, len(raw), raw))
	wantError(t, e.postFrames(t, w, chunkBase+"/batch-upload", bad.Bytes()), apierr.HashMismatch)

	wantError(t, e.postFrames(t, e.tokens["reader"], chunkBase+"/batch-upload", stream), apierr.Forbidden)
	empty := e.postFrames(t, w, chunkBase+"/batch-upload", nil)
	require.JSONEq(t, `{"created":0,"existed":0}`, string(empty.body))
}

func TestChunkBatchDownload(t *testing.T) {
	e := newRepoEnv(t)
	w, rd := e.tokens["writer"], e.tokens["reader"]
	hashes, stream := frameStream(t, []byte{1, 2, 3, 4})
	require.Equal(t, 200, e.postFrames(t, w, chunkBase+"/batch-upload", stream).StatusCode)

	order := []hash.Hash{hashes[3], hashes[0], hashes[2]}
	r := e.call(t, "POST", chunkBase+"/batch-download", rd, api.HashesRequest{Hashes: order})
	require.Equal(t, 200, r.StatusCode)
	require.Equal(t, frames.ContentType, r.Header.Get("Content-Type"))
	fr := frames.NewReader(bytes.NewReader(r.body))
	for _, want := range order {
		f, err := fr.Next()
		require.NoError(t, err)
		require.Equal(t, want, f.Hash)
		raw, err := compress.Decode(f.Data, f.Compression, f.RawSize)
		require.NoError(t, err)
		require.Equal(t, want, hash.Sum(raw))
	}
	_, err := fr.Next()
	require.ErrorIs(t, err, io.EOF)

	absent := hash.Sum([]byte("absent"))
	miss := e.call(t, "POST", chunkBase+"/batch-download", rd, api.HashesRequest{Hashes: []hash.Hash{hashes[0], absent}})
	wantError(t, miss, apierr.ChunkMissing)
	require.Contains(t, string(miss.body), absent.String())
	wantError(t, e.call(t, "POST", chunkBase+"/batch-download", rd, api.HashesRequest{Hashes: make([]hash.Hash, 4097)}), apierr.ValidationFailed)
	wantError(t, e.call(t, "POST", chunkBase+"/batch-download", e.tokens["stranger"], api.HashesRequest{}), apierr.NotFound)
}

// T2.1: ten goroutines upload the same chunk: no errors, one row, a good file.
func TestChunkParallelUpload(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	raw := chunkData(9, 3<<20)
	h := hash.Sum(raw)
	stored, code := compress.Encode(raw)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
		results = make([]reply, 10)
	)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = e.putChunk(t, w, chunkBase+"/"+h.String(), code, len(raw), stored)
			if results[i].StatusCode == http.StatusCreated {
				mu.Lock()
				created++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	for _, r := range results {
		require.Contains(t, []int{200, 201}, r.StatusCode, string(r.body))
	}
	require.Equal(t, 1, created, "exactly one upload created the chunk")
	require.Equal(t, 1, e.chunkRows(t, h))

	var repoUUID string
	require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(), `SELECT uuid FROM repos WHERE name = 'villa'`).Scan(&repoUUID))
	onDisk, err := os.ReadFile(e.chunks.Path(repoUUID, h))
	require.NoError(t, err)
	require.Equal(t, stored, onDisk)
	back, err := compress.Decode(onDisk, code, len(raw))
	require.NoError(t, err)
	require.Equal(t, h, hash.Sum(back))
	// No temporary files are left.
	require.Empty(t, listFiles(t, e.tmpDir), "the temporary directory is empty")

	// A chunk whose file was lost is put back by the next upload.
	require.NoError(t, os.Remove(e.chunks.Path(repoUUID, h)))
	r := e.putChunk(t, w, chunkBase+"/"+h.String(), code, len(raw), stored)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	onDisk, err = os.ReadFile(e.chunks.Path(repoUUID, h))
	require.NoError(t, err)
	require.Equal(t, stored, onDisk)
}

func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var out []string
	for _, en := range entries {
		out = append(out, en.Name())
	}
	return out
}
