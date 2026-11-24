package db

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/s2gamb/music/internal/models"
)

type fakeRow struct {
	scanFn func(dest ...any) error
}

func (r fakeRow) Scan(dest ...any) error {
	return r.scanFn(dest...)
}

type fakeTx struct {
	pgx.Tx
	queryRowFn func(ctx context.Context, sql string, args ...any) pgx.Row
	commitErr  error
	committed  bool
	rolledBack bool
}

func (tx *fakeTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.queryRowFn(ctx, sql, args...)
}

func (tx *fakeTx) Commit(_ context.Context) error {
	if tx.commitErr != nil {
		return tx.commitErr
	}
	tx.committed = true
	return nil
}

func (tx *fakeTx) Rollback(_ context.Context) error {
	if !tx.committed {
		tx.rolledBack = true
	}
	return nil
}

type fakePool struct {
	beginFn func(ctx context.Context) (pgx.Tx, error)
	closed  bool
}

func (p *fakePool) Begin(ctx context.Context) (pgx.Tx, error) {
	return p.beginFn(ctx)
}

func (p *fakePool) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (p *fakePool) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, nil
}

func (p *fakePool) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	return fakeRow{scanFn: func(dest ...any) error { return nil }}
}

func (p *fakePool) Close() {
	p.closed = true
}

func TestCreateAlbumWithTracks_SuccessAndDuplicateSkip(t *testing.T) {
	var tx *fakeTx
	nextTrackID := 100
	seenFileIDs := map[string]bool{"dup-file-id": true}

	pool := &fakePool{
		beginFn: func(_ context.Context) (pgx.Tx, error) {
			tx = &fakeTx{
				queryRowFn: func(_ context.Context, sql string, args ...any) pgx.Row {
					if strings.Contains(sql, "INSERT INTO albums") {
						return fakeRow{scanFn: func(dest ...any) error {
							*(dest[0].(*int)) = 42
							return nil
						}}
					}
					if strings.Contains(sql, "INSERT INTO tracks") {
						if !strings.Contains(sql, "ON CONFLICT (file_id) DO NOTHING") {
							t.Fatalf("expected ON CONFLICT (file_id) DO NOTHING in SQL: %s", sql)
						}
						fileID := args[6].(string)
						if seenFileIDs[fileID] {
							return fakeRow{scanFn: func(dest ...any) error {
								return pgx.ErrNoRows
							}}
						}
						seenFileIDs[fileID] = true
						nextTrackID++
						id := nextTrackID
						return fakeRow{scanFn: func(dest ...any) error {
							*(dest[0].(*int)) = id
							return nil
						}}
					}
					t.Fatalf("unexpected SQL: %s", sql)
					return nil
				},
			}
			return tx, nil
		},
	}

	repo := &Repository{pool: pool}
	album := &models.Album{
		Name:        "Discovery",
		Artist:      "Daft Punk",
		Year:        2001,
		CoverFileID: "cover-1",
	}
	tracks := []*models.Track{
		{Filename: "01.mp3", Title: "One More Time", Duration: 5*time.Minute + 20*time.Second, FileID: "file-1"},
		{Filename: "02.mp3", Title: "Duplicate", Duration: 3 * time.Minute, FileID: "dup-file-id"},
		nil,
		{Filename: "03.mp3", Title: "Aerodynamic", Duration: 3*time.Minute + 27*time.Second, FileID: "file-3"},
	}

	albumID, inserted, err := repo.CreateAlbumWithTracks(context.Background(), album, tracks)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if albumID != 42 || album.ID != 42 {
		t.Fatalf("expected albumID=42, got albumID=%d album.ID=%d", albumID, album.ID)
	}
	if inserted != 2 {
		t.Fatalf("expected inserted=2, got %d", inserted)
	}
	if !tx.committed {
		t.Fatal("expected transaction to be committed")
	}
	if tx.rolledBack {
		t.Fatal("expected transaction not to be rolled back")
	}
	if tracks[0].AlbumID != 42 || tracks[0].ID != 101 {
		t.Fatalf("unexpected track 0 state: %+v", tracks[0])
	}
	if tracks[1].AlbumID != 42 || tracks[1].ID != 0 {
		t.Fatalf("unexpected duplicate track state: %+v", tracks[1])
	}
	if tracks[3].AlbumID != 42 || tracks[3].ID != 102 {
		t.Fatalf("unexpected track 3 state: %+v", tracks[3])
	}
}

func TestCreateAlbumWithTracks_RollbackOnTrackError(t *testing.T) {
	var tx *fakeTx
	dbErr := errors.New("connection lost")

	pool := &fakePool{
		beginFn: func(_ context.Context) (pgx.Tx, error) {
			tx = &fakeTx{
				queryRowFn: func(_ context.Context, sql string, _ ...any) pgx.Row {
					if strings.Contains(sql, "INSERT INTO albums") {
						return fakeRow{scanFn: func(dest ...any) error {
							*(dest[0].(*int)) = 7
							return nil
						}}
					}
					return fakeRow{scanFn: func(dest ...any) error {
						return dbErr
					}}
				},
			}
			return tx, nil
		},
	}

	repo := &Repository{pool: pool}
	album := &models.Album{Name: "Test"}
	tracks := []*models.Track{{Filename: "01.mp3", FileID: "f1"}}

	albumID, inserted, err := repo.CreateAlbumWithTracks(context.Background(), album, tracks)
	if !errors.Is(err, dbErr) {
		t.Fatalf("expected wrapped dbErr, got %v", err)
	}
	if albumID != 0 || inserted != 0 {
		t.Fatalf("expected 0, 0 on error; got %d, %d", albumID, inserted)
	}
	if tx.committed {
		t.Fatal("expected transaction not to be committed")
	}
	if !tx.rolledBack {
		t.Fatal("expected transaction to be rolled back")
	}
}

func TestCreateAlbumWithTracks_RollbackOnAlbumError(t *testing.T) {
	var tx *fakeTx
	dbErr := errors.New("album insert failed")

	pool := &fakePool{
		beginFn: func(_ context.Context) (pgx.Tx, error) {
			tx = &fakeTx{
				queryRowFn: func(_ context.Context, _ string, _ ...any) pgx.Row {
					return fakeRow{scanFn: func(dest ...any) error {
						return dbErr
					}}
				},
			}
			return tx, nil
		},
	}

	repo := &Repository{pool: pool}
	_, _, err := repo.CreateAlbumWithTracks(context.Background(), &models.Album{Name: "Bad"}, nil)
	if !errors.Is(err, dbErr) {
		t.Fatalf("expected wrapped dbErr, got %v", err)
	}
	if tx.committed || !tx.rolledBack {
		t.Fatalf("expected rollback without commit; committed=%v rolledBack=%v", tx.committed, tx.rolledBack)
	}
}

func TestCreateAlbumWithTracks_NilAlbum(t *testing.T) {
	repo := &Repository{pool: &fakePool{
		beginFn: func(_ context.Context) (pgx.Tx, error) {
			t.Fatal("Begin should not be called for nil album")
			return nil, nil
		},
	}}

	_, _, err := repo.CreateAlbumWithTracks(context.Background(), nil, nil)
	if err == nil {
		t.Fatal("expected error for nil album")
	}
}

func TestCreateAlbumWithTracks_CommitError(t *testing.T) {
	commitErr := errors.New("commit failed")
	pool := &fakePool{
		beginFn: func(_ context.Context) (pgx.Tx, error) {
			return &fakeTx{
				commitErr: commitErr,
				queryRowFn: func(_ context.Context, _ string, _ ...any) pgx.Row {
					return fakeRow{scanFn: func(dest ...any) error {
						*(dest[0].(*int)) = 9
						return nil
					}}
				},
			}, nil
		},
	}

	repo := &Repository{pool: pool}
	albumID, inserted, err := repo.CreateAlbumWithTracks(context.Background(), &models.Album{Name: "Empty"}, nil)
	if !errors.Is(err, commitErr) {
		t.Fatalf("expected commitErr, got %v", err)
	}
	if albumID != 0 || inserted != 0 {
		t.Fatalf("expected 0, 0 on commit error; got %d, %d", albumID, inserted)
	}
}

func TestRepository_Close(t *testing.T) {
	pool := &fakePool{}
	repo := &Repository{pool: pool}
	repo.Close(context.Background())
	if !pool.closed {
		t.Fatal("expected pool.Close() to be called")
	}

	var nilPoolRepo Repository
	nilPoolRepo.Close(context.Background()) // must not panic
}
