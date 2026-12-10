package engine

import (
	"bytes"
	"context"
	"crypto/sha1"
	"io"
	"testing"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// openDiskPiece opens piece 0 of a one-piece torrent in disk storage at dir.
func openDiskPiece(t *testing.T, dir string, data []byte) storage.PieceImpl {
	t.Helper()
	sum := sha1.Sum(data)
	info := &metainfo.Info{
		Name:        "file.bin",
		Length:      int64(len(data)),
		PieceLength: int64(len(data)),
		Pieces:      sum[:],
	}
	s, err := newDiskStorage(dir)
	if err != nil {
		t.Fatalf("newDiskStorage: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tor, err := s.OpenTorrent(context.Background(), info, metainfo.Hash{1})
	if err != nil {
		t.Fatalf("OpenTorrent: %v", err)
	}
	t.Cleanup(func() {
		if tor.Close != nil {
			_ = tor.Close()
		}
	})
	if tor.PieceWithHash != nil {
		return tor.PieceWithHash(info.Piece(0), g.Some(sum[:]))
	}
	return tor.Piece(info.Piece(0))
}

// TestDiskPieceHidesWriterTo guards the CIFS fix: hashing must not go through
// the file piece's WriteTo (lseek SEEK_DATA fails with EIO on SMB mounts).
func TestDiskPieceHidesWriterTo(t *testing.T) {
	p := openDiskPiece(t, t.TempDir(), bytes.Repeat([]byte{7}, 16<<10))
	if _, ok := p.(io.WriterTo); ok {
		t.Fatal("disk piece exposes io.WriterTo; hashing would use SEEK_DATA")
	}
}

// TestDiskPieceHashesThroughReadAt checks that a piece written to disk storage
// reads back intact through ReadAt, the path hashing takes without io.WriterTo.
func TestDiskPieceHashesThroughReadAt(t *testing.T) {
	data := bytes.Repeat([]byte("fluxtorrent"), 1600)[:16<<10]
	impl := openDiskPiece(t, t.TempDir(), data)
	if _, err := impl.WriteAt(data, 0); err != nil {
		t.Fatalf("WriteAt: %v", err)
	}
	h := sha1.New()
	if _, err := io.CopyN(h, io.NewSectionReader(impl, 0, int64(len(data))), int64(len(data))); err != nil {
		t.Fatalf("read for hash: %v", err)
	}
	if got, want := h.Sum(nil), sha1.Sum(data); !bytes.Equal(got, want[:]) {
		t.Fatalf("hash mismatch: got %x want %x", got, want)
	}
}
