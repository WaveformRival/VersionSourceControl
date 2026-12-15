package api

import "avcs/pkg/core/hash"

// HashesRequest is the body of the endpoints that take a list of hashes:
// chunks/missing, blobs/missing, blobs/manifests and chunks/batch-download.
type HashesRequest struct {
	Hashes List[hash.Hash] `json:"hashes"`
}

// MissingResponse is the response of chunks/missing and blobs/missing; the
// order of the request is kept.
type MissingResponse struct {
	Missing List[hash.Hash] `json:"missing"`
}

// PutChunkResponse is the response of PUT /repos/{repo}/chunks/{hash}: 201
// when Created is true, 200 when the chunk already existed.
type PutChunkResponse struct {
	Hash    hash.Hash `json:"hash"`
	Created bool      `json:"created"`
}

// BatchUploadResponse is the response of POST /repos/{repo}/chunks/batch-upload.
type BatchUploadResponse struct {
	Created int `json:"created"`
	Existed int `json:"existed"`
}

// BlobChunk is a reference from a blob to one of its chunks.
type BlobChunk struct {
	// Hash is the hash of the chunk.
	Hash hash.Hash `json:"h"`
	// Size is the uncompressed size of the chunk.
	Size int64 `json:"s"`
}

// Blob is a blob registration: the whole file as a list of chunks.
type Blob struct {
	Hash   hash.Hash       `json:"hash"`
	Size   int64           `json:"size"`
	Chunks List[BlobChunk] `json:"chunks"`
}

// RegisterBlobsRequest is the body of POST /repos/{repo}/blobs.
type RegisterBlobsRequest struct {
	Blobs List[Blob] `json:"blobs"`
}

// RegisterBlobsResponse is the response of POST /repos/{repo}/blobs.
type RegisterBlobsResponse struct {
	Created List[hash.Hash] `json:"created"`
	Existed List[hash.Hash] `json:"existed"`
}

// ManifestChunk is a chunk of a blob as the server stores it.
type ManifestChunk struct {
	// Hash is the hash of the chunk.
	Hash hash.Hash `json:"h"`
	// Size is the uncompressed size.
	Size int64 `json:"s"`
	// StoredSize is the size of the stored bytes.
	StoredSize int64 `json:"z"`
	// Compression is the compression code of the stored bytes.
	Compression int `json:"c"`
}

// Manifest is the list of chunks of a blob.
type Manifest struct {
	Hash   hash.Hash           `json:"hash"`
	Size   int64               `json:"size"`
	Chunks List[ManifestChunk] `json:"chunks"`
}

// ManifestsResponse is the response of POST /repos/{repo}/blobs/manifests.
type ManifestsResponse struct {
	Manifests List[Manifest] `json:"manifests"`
}
