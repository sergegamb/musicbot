package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/s2gamb/music/internal/models"
)

type dbPool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Close()
}

var _ dbPool = (*pgxpool.Pool)(nil)

type Repository struct {
	pool dbPool
}

func NewRepository(ctx context.Context, dbURL string) (*Repository, error) {
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return nil, fmt.Errorf("unable to create connection pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("unable to connect to database: %w", err)
	}
	return &Repository{pool: pool}, nil
}

func (r *Repository) Close(_ context.Context) {
	if r.pool != nil {
		r.pool.Close()
	}
}

func (r *Repository) CreateAlbum(ctx context.Context, album *models.Album) (int, error) {
	err := r.pool.QueryRow(ctx,
		"INSERT INTO albums (name, artist, year, cover_file_id) VALUES ($1, $2, $3, $4) RETURNING id",
		album.Name, album.Artist, album.Year, album.CoverFileID).Scan(&album.ID)
	if err != nil {
		return 0, fmt.Errorf("failed to insert album: %w", err)
	}
	return album.ID, nil
}

func (r *Repository) CreateAlbumWithTracks(ctx context.Context, album *models.Album, tracks []*models.Track) (albumID int, insertedTracks int, err error) {
	if album == nil {
		return 0, 0, errors.New("album must not be nil")
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx,
		"INSERT INTO albums (name, artist, year, cover_file_id) VALUES ($1, $2, $3, $4) RETURNING id",
		album.Name, album.Artist, album.Year, album.CoverFileID).Scan(&album.ID)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to insert album: %w", err)
	}

	for _, track := range tracks {
		if track == nil {
			continue
		}
		track.AlbumID = album.ID
		err = tx.QueryRow(ctx,
			"INSERT INTO tracks (album_id, filename, title, artist, album, duration, file_id) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (file_id) DO NOTHING RETURNING id",
			track.AlbumID, track.Filename, track.Title, track.Artist, track.Album, track.Duration.String(), track.FileID).Scan(&track.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return 0, 0, fmt.Errorf("failed to insert track %q: %w", track.Filename, err)
		}
		insertedTracks++
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, 0, fmt.Errorf("failed to commit album transaction: %w", err)
	}

	return album.ID, insertedTracks, nil
}

func (r *Repository) GetAlbum(ctx context.Context, name string) (*models.Album, error) {
	var a models.Album
	err := r.pool.QueryRow(ctx, "SELECT id, name, artist, year, cover_file_id FROM albums WHERE name = $1", name).Scan(&a.ID, &a.Name, &a.Artist, &a.Year, &a.CoverFileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying album by name: %w", err)
	}
	return &a, nil
}

func (r *Repository) GetAlbumByID(ctx context.Context, id int) (*models.Album, error) {
	var a models.Album
	err := r.pool.QueryRow(ctx, "SELECT id, name, artist, year, cover_file_id FROM albums WHERE id = $1", id).Scan(&a.ID, &a.Name, &a.Artist, &a.Year, &a.CoverFileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying album by ID: %w", err)
	}
	return &a, nil
}

func (r *Repository) UpdateAlbum(ctx context.Context, album *models.Album) error {
	_, err := r.pool.Exec(ctx,
		"UPDATE albums SET year = $1, cover_file_id = $2 WHERE id = $3",
		album.Year, album.CoverFileID, album.ID)
	return err
}

func (r *Repository) GetAllAlbums(ctx context.Context) ([]*models.Album, error) {
	rows, err := r.pool.Query(ctx, "SELECT id, name, artist, year, cover_file_id FROM albums")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var albums []*models.Album
	for rows.Next() {
		var a models.Album
		if err := rows.Scan(&a.ID, &a.Name, &a.Artist, &a.Year, &a.CoverFileID); err != nil {
			return nil, err
		}
		albums = append(albums, &a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return albums, nil
}

func (r *Repository) CreateTrack(ctx context.Context, track *models.Track) (int, error) {
	err := r.pool.QueryRow(ctx,
		"INSERT INTO tracks (album_id, filename, title, artist, album, duration, file_id) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id",
		track.AlbumID, track.Filename, track.Title, track.Artist, track.Album, track.Duration.String(), track.FileID).Scan(&track.ID)
	if err != nil {
		return 0, fmt.Errorf("failed to insert track: %w", err)
	}
	return track.ID, nil
}

func (r *Repository) GetTrackByID(ctx context.Context, id int) (*models.Track, error) {
	var track models.Track
	err := r.pool.QueryRow(ctx,
		"SELECT id, album_id, filename, title, artist, album, duration, file_id FROM tracks WHERE id = $1",
		id).Scan(&track.ID, &track.AlbumID, &track.Filename, &track.Title, &track.Artist, &track.Album, &track.Duration, &track.FileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying track by ID: %w", err)
	}
	return &track, nil
}

func (r *Repository) GetTrackByFilename(ctx context.Context, filename string) (*models.Track, error) {
	var track models.Track
	err := r.pool.QueryRow(ctx,
		"SELECT id, album_id, filename, title, artist, album, duration, file_id FROM tracks WHERE filename = $1",
		filename).Scan(&track.ID, &track.AlbumID, &track.Filename, &track.Title, &track.Artist, &track.Album, &track.Duration, &track.FileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying track by filename: %w", err)
	}
	return &track, nil
}

func (r *Repository) GetTracksByAlbumID(ctx context.Context, albumID int) ([]*models.Track, error) {
	var tracks []*models.Track
	rows, err := r.pool.Query(ctx,
		"SELECT id, album_id, filename, title, artist, album, duration, file_id FROM tracks WHERE album_id = $1",
		albumID)
	if err != nil {
		return nil, fmt.Errorf("querying tracks by album ID: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var track models.Track
		if err := rows.Scan(&track.ID, &track.AlbumID, &track.Filename, &track.Title, &track.Artist, &track.Album, &track.Duration, &track.FileID); err != nil {
			return nil, fmt.Errorf("scanning track: %w", err)
		}
		tracks = append(tracks, &track)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating tracks by album ID: %w", err)
	}
	return tracks, nil
}
