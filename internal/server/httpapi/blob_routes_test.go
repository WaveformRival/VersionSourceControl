package httpapi_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

const blobBase = "/api/v1/repos/villa/blobs"

// uploadParts puts the parts of a file as chunks and returns the blob that
// describes the file made of them.
func (e *authEnv) uploadParts(t *testing.T, token string, parts ...[]byte) api.Blob {
	t.Helper()
	hr := hash.NewHasher()
	var b api.Blob
	for _, p := range parts {
		h := hash.Sum(p)
		stored, code := compress.Encode(p)
		r := e.putChunk(t, token, chunkBase+"/"+h.String(), code, len(p), stored)
		require.Contains(t, []int{200, 201}, r.StatusCode, string(r.body))
		_, err := hr.Write(p)
		require.NoError(t, err)
		b.Size += int64(len(p))
		b.Chunks = append(b.Chunks, api.BlobChunk{Hash: h, Size: int64(len(p))})
	}
	b.Hash = hr.Sum()
	return b
}

// S7: a blob without a chunk, with a wrong hash, a good one, a repeat; and the
// manifest with the chunks in order, with z and c.
func TestBlobRegister(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	text := bytes16k('a') // compressible: code 1
	noise := chunkData(5, 70_000)
	blob := e.uploadParts(t, w, text, noise, text)

	// A chunk that was never uploaded.
	ghost := chunkData(99, 1000)
	lost := api.Blob{Hash: hash.Sum(ghost), Size: int64(len(ghost)), Chunks: []api.BlobChunk{{Hash: hash.Sum(ghost), Size: int64(len(ghost))}}}
	r := e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{lost}})
	wantError(t, r, apierr.ChunkMissing)
	require.Contains(t, string(r.body), hash.Sum(ghost).String())

	wrong := blob
	wrong.Hash = hash.Sum([]byte("not the file"))
	wantError(t, e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{wrong}}), apierr.HashMismatch)

	bad := blob
	bad.Size++
	wantError(t, e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{bad}}), apierr.ValidationFailed)
	badSize := blob
	badSize.Chunks = append([]api.BlobChunk(nil), blob.Chunks...)
	badSize.Chunks[1].Size--
	badSize.Size--
	wantError(t, e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{badSize}}), apierr.ValidationFailed)

	var resp api.RegisterBlobsResponse
	r = e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{blob}})
	require.Equal(t, 200, r.StatusCode, string(r.body))
	require.NoError(t, json.Unmarshal(r.body, &resp))
	require.Equal(t, []hash.Hash{blob.Hash}, []hash.Hash(resp.Created))
	require.Empty(t, resp.Existed)

	r = e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{blob}})
	require.JSONEq(t, `{"created":[],"existed":["`+blob.Hash.String()+`"]}`, string(r.body))

	// missing
	other := hash.Sum([]byte("other"))
	r = e.call(t, "POST", blobBase+"/missing", w, api.HashesRequest{Hashes: []hash.Hash{other, blob.Hash, other}})
	require.JSONEq(t, `{"missing":["`+other.String()+`"]}`, string(r.body))

	// manifests, read by a reader
	r = e.call(t, "POST", blobBase+"/manifests", e.tokens["reader"], api.HashesRequest{Hashes: []hash.Hash{blob.Hash}})
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var mr api.ManifestsResponse
	require.NoError(t, json.Unmarshal(r.body, &mr))
	require.Len(t, mr.Manifests, 1)
	m := mr.Manifests[0]
	require.Equal(t, blob.Hash, m.Hash)
	require.Equal(t, blob.Size, m.Size)
	require.Len(t, m.Chunks, 3)
	textStored, textCode := compress.Encode(text)
	noiseStored, noiseCode := compress.Encode(noise)
	require.Equal(t, 1, textCode)
	require.Equal(t, api.ManifestChunk{Hash: hash.Sum(text), Size: int64(len(text)), StoredSize: int64(len(textStored)), Compression: textCode}, m.Chunks[0])
	require.Equal(t, api.ManifestChunk{Hash: hash.Sum(noise), Size: int64(len(noise)), StoredSize: int64(len(noiseStored)), Compression: noiseCode}, m.Chunks[1])
	require.Equal(t, m.Chunks[0], m.Chunks[2])

	r = e.call(t, "POST", blobBase+"/manifests", e.tokens["reader"], api.HashesRequest{Hashes: []hash.Hash{blob.Hash, other}})
	wantError(t, r, apierr.BlobMissing)
	require.Contains(t, string(r.body), other.String())

	// rights
	wantError(t, e.call(t, "POST", blobBase, e.tokens["reader"], api.RegisterBlobsRequest{}), apierr.Forbidden)
	wantError(t, e.call(t, "POST", blobBase+"/missing", e.tokens["reader"], api.HashesRequest{}), apierr.Forbidden)
	wantError(t, e.call(t, "POST", blobBase+"/manifests", e.tokens["stranger"], api.HashesRequest{}), apierr.NotFound)
}

func bytes16k(b byte) []byte {
	out := make([]byte, 16<<10)
	for i := range out {
		out[i] = b
	}
	return out
}

func TestBlobEmptyAndLimits(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]

	empty := api.Blob{Hash: hash.Sum(nil), Size: 0, Chunks: []api.BlobChunk{}}
	r := e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{empty}})
	require.Equal(t, 200, r.StatusCode, string(r.body))
	require.Contains(t, string(r.body), `"created":["`+empty.Hash.String())
	r = e.call(t, "POST", blobBase+"/manifests", w, api.HashesRequest{Hashes: []hash.Hash{empty.Hash}})
	require.Contains(t, string(r.body), `"chunks":[]`)

	// max_file_size_mb of the repository
	rr := e.call(t, "PATCH", "/api/v1/repos/villa", e.tokens["root"], api.UpdateRepoRequest{Settings: &api.RepoSettings{MaxFileSizeMB: 1}})
	require.Equal(t, 200, rr.StatusCode, string(rr.body))
	big := api.Blob{Hash: hash.Sum([]byte("big")), Size: 2 << 20, Chunks: []api.BlobChunk{{Hash: hash.Sum([]byte("x")), Size: 1 << 20}, {Hash: hash.Sum([]byte("y")), Size: 1 << 20}}}
	r = e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{big}})
	wantError(t, r, apierr.FileTooLarge)
	require.Contains(t, string(r.body), `"limit_mb":1`)

	// request limits
	many := make([]api.Blob, 1001)
	wantError(t, e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: many}), apierr.ValidationFailed)
	wantError(t, e.call(t, "POST", blobBase+"/missing", w, api.HashesRequest{Hashes: make([]hash.Hash, 10001)}), apierr.ValidationFailed)
	wantError(t, e.call(t, "POST", blobBase+"/manifests", w, api.HashesRequest{Hashes: make([]hash.Hash, 1001)}), apierr.ValidationFailed)
	zero := api.Blob{Hash: hash.Sum([]byte("z")), Size: 0, Chunks: []api.BlobChunk{{Hash: hash.Sum(nil), Size: 0}}}
	wantError(t, e.call(t, "POST", blobBase, w, api.RegisterBlobsRequest{Blobs: []api.Blob{zero}}), apierr.ValidationFailed)
}
