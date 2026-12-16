package blobs_test

import (
	"context"
	"database/sql"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/blobs"
	"avcs/internal/server/chunks"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

// BenchmarkRegister1GiB registers a blob of 1 GiB (1024 chunks of 1 MiB, half
// of them compressible). T2.2 asks for under 3 seconds.
func BenchmarkRegister1GiB(b *testing.B) {
	ctx := context.Background()
	dir := b.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))
	d, err := db.Open(ctx, filepath.Join(dir, db.FileName), db.Options{Clock: clk})
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, d.Close()) })
	cs, err := chunks.New(chunks.Options{DB: d, Clock: clk, ObjectsDir: filepath.Join(dir, "objects"), TmpDir: filepath.Join(dir, "tmp")})
	require.NoError(b, err)
	repo := chunks.Repo{ID: 1, UUID: "bench"}
	require.NoError(b, d.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO repos (id, uuid, name, name_key, description, default_branch, settings_json, next_commit_id, archived, created_by, created_at)
			 VALUES (1, 'bench', 'bench', 'bench', '', 'main', '{"max_file_size_mb":51200}', 1, 0, NULL, 'x')`)
		return err
	}))

	rng := rand.New(rand.NewPCG(1, 2))
	hr := hash.NewHasher()
	blob := api.Blob{}
	for i := range 1024 {
		raw := make([]byte, 1<<20)
		if i%2 == 0 {
			for j := range raw {
				raw[j] = byte(rng.Uint32())
			}
		} else {
			copy(raw, []byte("compressible text "))
			raw[len(raw)-1] = byte(i)
		}
		h := hash.Sum(raw)
		stored, code := compress.Encode(raw)
		_, err := cs.Put(ctx, repo, h, code, len(raw), stored)
		require.NoError(b, err)
		_, _ = hr.Write(raw)
		blob.Size += int64(len(raw))
		blob.Chunks = append(blob.Chunks, api.BlobChunk{Hash: h, Size: int64(len(raw))})
	}
	blob.Hash = hr.Sum()
	svc := blobs.New(d, clk, cs)

	b.ResetTimer()
	for range b.N {
		resp, err := svc.Register(ctx, repo, []api.Blob{blob})
		require.NoError(b, err)
		require.Len(b, resp.Created, 1)
		b.StopTimer()
		require.NoError(b, d.WriteTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM blob_chunks`); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM blobs`)
			return err
		}))
		b.StartTimer()
	}
}
