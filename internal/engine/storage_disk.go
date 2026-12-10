package engine

import (
	"context"
	"os"
	"path/filepath"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// newDiskStorage returns a file-backed storage rooted at path (SPEC §6.1 disk mode).
func newDiskStorage(path string) (storage.ClientImplCloser, error) {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, err
	}
	return readAtHashingStorage{storage.NewFile(filepath.Clean(path))}, nil
}

// readAtHashingStorage makes piece hashing read data with ReadAt.
//
// anacrolix/torrent hashes a piece through its io.WriterTo when the piece
// offers one. The file piece's WriteTo finds data with lseek(SEEK_DATA), and on
// CIFS/SMB mounts (a Samba NAS) that call fails with EIO for files being
// written. The piece then never verifies and streaming stalls. Without
// WriteTo, the library falls back to plain ReadAt, which works on every
// filesystem; holes read as zeroes either way, so the hash is the same.
type readAtHashingStorage struct {
	storage.ClientImplCloser
}

func (s readAtHashingStorage) OpenTorrent(
	ctx context.Context, info *metainfo.Info, infoHash metainfo.Hash,
) (storage.TorrentImpl, error) {
	t, err := s.ClientImplCloser.OpenTorrent(ctx, info, infoHash)
	if err != nil {
		return t, err
	}
	if piece := t.Piece; piece != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl {
			return readAtPiece{piece(p)}
		}
	}
	if piece := t.PieceWithHash; piece != nil {
		t.PieceWithHash = func(p metainfo.Piece, hash g.Option[[]byte]) storage.PieceImpl {
			return readAtPiece{piece(p, hash)}
		}
	}
	return t, nil
}

// readAtPiece exposes only the PieceImpl methods, so io.WriterTo is hidden.
type readAtPiece struct {
	storage.PieceImpl
}
