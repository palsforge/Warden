package oodle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestVectors(t *testing.T) {
	b, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vs []struct {
		ID, File, Expect string
		Size             int    `json:"decompressed_size"`
		SHA              string `json:"sha256"`
	}
	if err := json.Unmarshal(b, &vs); err != nil {
		t.Fatal(err)
	}
	if len(vs) < 60 {
		t.Fatalf("only %d vectors", len(vs))
	}
	for _, v := range vs {
		src, err := os.ReadFile(filepath.Join("testdata", v.File))
		if err != nil {
			t.Fatal(err)
		}
		out, _, err := Decode(src, v.Size)
		switch v.Expect {
		case "decode":
			if err != nil {
				t.Errorf("%s: %v", v.ID, err)
				continue
			}
			sum := sha256.Sum256(out)
			if hex.EncodeToString(sum[:]) != v.SHA {
				t.Errorf("%s: wrong output", v.ID)
			}
		case "reject":
			if err == nil {
				t.Errorf("%s: decoded a stream that must be rejected", v.ID)
			}
		}
	}
}

func TestStoredRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for _, n := range []int{0, 1, 7, blockSize - 1, blockSize, blockSize + 1, 3*blockSize + 12345} {
		in := make([]byte, n)
		r.Read(in)
		enc := EncodeStored(in)
		out, used, err := Decode(enc, n)
		if err != nil || used != len(enc) || !bytes.Equal(out, in) {
			t.Fatalf("%d bytes: err=%v used=%d/%d same=%v", n, err, used, len(enc), bytes.Equal(out, in))
		}
	}
}

func TestBadInput(t *testing.T) {
	enc := EncodeStored(bytes.Repeat([]byte("palworld"), 1000))
	if _, _, err := Decode(enc[:len(enc)-1], 8000); !errors.Is(err, ErrTruncated) {
		t.Fatalf("truncated: %v", err)
	}
	bad := append([]byte(nil), enc...)
	bad[0] = 0x00
	if _, _, err := Decode(bad, 8000); err == nil {
		t.Fatal("bad header accepted")
	}
	lev := append([]byte(nil), enc...)
	lev[1] = 0x0C
	var u *UnsupportedError
	if _, _, err := Decode(lev, 8000); !errors.As(err, &u) {
		t.Fatalf("Leviathan: %v", err)
	}
	// Random garbage never panics.
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 2000; i++ {
		b := make([]byte, r.Intn(300))
		r.Read(b)
		if len(b) > 1 {
			b[0] = 0x8C
			b[1] = 0x0A
		}
		Decode(b, r.Intn(5000))
	}
}
