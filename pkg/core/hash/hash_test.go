package hash

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const emptyHash = "af1349b9f5f9a1a6a0404dea36dcc9499bcb25c9adc112b7cc9a93cae41f3262"

// officialInput returns the input defined by the official BLAKE3 test vectors:
// n bytes where byte i equals i mod 251.
func officialInput(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

func TestSumEmpty(t *testing.T) {
	require.Equal(t, emptyHash, Sum([]byte("")).String())
	require.Equal(t, emptyHash, Sum(nil).String())
	require.Equal(t, emptyHash, NewHasher().Sum().String())
}

// TestOfficialVectors checks the first 32 bytes of the "hash" field of the
// official BLAKE3 test_vectors.json (BLAKE3-team/BLAKE3, test_vectors/).
func TestOfficialVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/blake3_vectors.json")
	require.NoError(t, err)

	var vectors []struct {
		InputLen int    `json:"input_len"`
		Hash     string `json:"hash"`
	}
	require.NoError(t, json.Unmarshal(raw, &vectors))
	require.NotEmpty(t, vectors)

	for _, v := range vectors {
		input := officialInput(v.InputLen)

		t.Run("sum", func(t *testing.T) {
			require.Equal(t, v.Hash, Sum(input).String(), "input_len=%d", v.InputLen)
		})
		t.Run("hasher one write", func(t *testing.T) {
			h := NewHasher()
			_, err := h.Write(input)
			require.NoError(t, err)
			require.Equal(t, v.Hash, h.Sum().String(), "input_len=%d", v.InputLen)
		})
		t.Run("hasher uneven writes", func(t *testing.T) {
			h := NewHasher()
			for rest := input; len(rest) > 0; {
				n := min(len(rest), 7)
				_, err := h.Write(rest[:n])
				require.NoError(t, err)
				rest = rest[n:]
			}
			require.Equal(t, v.Hash, h.Sum().String(), "input_len=%d", v.InputLen)
		})
	}
}

func TestParse(t *testing.T) {
	upper := strings.ToUpper(emptyHash)
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"valid", emptyHash, false},
		{"all zero", strings.Repeat("0", 64), false},
		{"all f", strings.Repeat("f", 64), false},
		{"empty", "", true},
		{"too short", emptyHash[:63], true},
		{"too long", emptyHash + "0", true},
		{"upper case", upper, true},
		{"mixed case", emptyHash[:32] + upper[32:], true},
		{"non-hex letter", emptyHash[:63] + "g", true},
		{"0x prefix", "0x" + emptyHash[:62], true},
		{"leading space", " " + emptyHash[:63], true},
		{"trailing newline", emptyHash[:63] + "\n", true},
		{"non-ASCII", strings.Repeat("я", 32), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.in)
			if tt.wantErr {
				require.Error(t, err)
				require.True(t, errors.Is(err, ErrInvalid), "error must wrap ErrInvalid: %v", err)
				require.True(t, got.IsZero(), "no partial result on error")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.in, got.String())
		})
	}
}

func TestStringRoundTrip(t *testing.T) {
	for _, n := range []int{0, 1, 64, 1025, 100000} {
		h := Sum(officialInput(n))
		s := h.String()
		require.Len(t, s, HexLen)
		require.Equal(t, strings.ToLower(s), s)

		back, err := Parse(s)
		require.NoError(t, err)
		require.Equal(t, h, back)
	}
}

func TestIsZero(t *testing.T) {
	require.True(t, Hash{}.IsZero())
	require.False(t, Sum(nil).IsZero())

	var h Hash
	h[Size-1] = 1
	require.False(t, h.IsZero())
}

func TestJSON(t *testing.T) {
	type doc struct {
		Blob Hash  `json:"blob"`
		Ptr  *Hash `json:"ptr"`
	}
	h := Sum([]byte("abc"))

	t.Run("marshal", func(t *testing.T) {
		out, err := json.Marshal(doc{Blob: h, Ptr: &h})
		require.NoError(t, err)
		want := `{"blob":"` + h.String() + `","ptr":"` + h.String() + `"}`
		require.Equal(t, want, string(out))
	})
	t.Run("marshal nil pointer is null", func(t *testing.T) {
		out, err := json.Marshal(doc{Blob: h})
		require.NoError(t, err)
		require.Equal(t, `{"blob":"`+h.String()+`","ptr":null}`, string(out))
	})
	t.Run("round trip", func(t *testing.T) {
		out, err := json.Marshal(doc{Blob: h, Ptr: &h})
		require.NoError(t, err)
		var back doc
		require.NoError(t, json.Unmarshal(out, &back))
		require.Equal(t, h, back.Blob)
		require.NotNil(t, back.Ptr)
		require.Equal(t, h, *back.Ptr)
	})
	t.Run("null keeps value and nils pointer", func(t *testing.T) {
		back := doc{Blob: h, Ptr: &h}
		require.NoError(t, json.Unmarshal([]byte(`{"blob":null,"ptr":null}`), &back))
		require.Equal(t, h, back.Blob)
		require.Nil(t, back.Ptr)
	})
	t.Run("zero hash is a string", func(t *testing.T) {
		out, err := json.Marshal(Hash{})
		require.NoError(t, err)
		require.Equal(t, `"`+strings.Repeat("0", 64)+`"`, string(out))
	})

	bad := []struct {
		name string
		in   string
	}{
		{"number", `123`},
		{"object", `{}`},
		{"boolean", `true`},
		{"empty string", `""`},
		{"short", `"abcd"`},
		{"upper case", `"` + strings.ToUpper(emptyHash) + `"`},
		{"non-hex", `"` + strings.Repeat("z", 64) + `"`},
	}
	for _, tt := range bad {
		t.Run("unmarshal bad "+tt.name, func(t *testing.T) {
			var got Hash
			err := json.Unmarshal([]byte(tt.in), &got)
			require.Error(t, err)
			require.True(t, got.IsZero(), "value must stay untouched on error")
		})
	}
}

func TestHasherSumKeepsState(t *testing.T) {
	data := officialInput(5000)
	h := NewHasher()

	_, err := h.Write(data[:2000])
	require.NoError(t, err)
	require.Equal(t, Sum(data[:2000]), h.Sum())
	require.Equal(t, Sum(data[:2000]), h.Sum(), "Sum must be repeatable")

	_, err = h.Write(data[2000:])
	require.NoError(t, err)
	require.Equal(t, Sum(data), h.Sum())
}

func TestHasherAsWriter(t *testing.T) {
	data := officialInput(3 << 20)
	h := NewHasher()
	n, err := io.Copy(h, bytes.NewReader(data))
	require.NoError(t, err)
	require.EqualValues(t, len(data), n)
	require.Equal(t, Sum(data), h.Sum())
}
