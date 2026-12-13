package palsave_test

import (
	"compress/zlib"
	"encoding/binary"
	"io"
)

func zlibWriter(w io.Writer) io.WriteCloser { return zlib.NewWriter(w) }

func le32(v int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(v)) }
