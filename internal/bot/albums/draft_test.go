package albums

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	appmodels "github.com/s2gamb/music/internal/models"
)

type apiCall struct {
	Method string
	Fields map[string]string
}

type fakeTelegram struct {
	mu          sync.Mutex
	calls       []apiCall
	nextMsgID   atomic.Int64
	editNotMod  bool
	server      *httptest.Server
	botInstance *bot.Bot
}

func newFakeTelegram(t *testing.T) *fakeTelegram {
	t.Helper()
	ft := &fakeTelegram{}
	ft.nextMsgID.Store(100)

	ft.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := strings.TrimPrefix(r.URL.Path, "/bottest-token/")
		fields := make(map[string]string)

		contentType := r.Header.Get("Content-Type")
		if strings.HasPrefix(contentType, "multipart/form-data") {
			if err := r.ParseMultipartForm(1 << 20); err == nil && r.MultipartForm != nil {
				for k, v := range r.MultipartForm.Value {
					if len(v) > 0 {
						fields[k] = v[0]
					}
				}
			}
		} else if err := r.ParseForm(); err == nil {
			for k, v := range r.Form {
				if len(v) > 0 {
					fields[k] = v[0]
				}
			}
		}

		ft.mu.Lock()
		ft.calls = append(ft.calls, apiCall{Method: method, Fields: fields})
		editNotMod := ft.editNotMod
		ft.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if method == "editMessageText" && editNotMod {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`))
			return
		}

		msgID := ft.nextMsgID.Add(1)
		resp := map[string]any{
			"ok": true,
			"result": map[string]any{
				"message_id": msgID,
				"chat":       map[string]any{"id": 1},
				"text":       fields["text"],
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(ft.server.Close)

	b, err := bot.New("test-token", bot.WithServerURL(ft.server.URL), bot.WithSkipGetMe())
	if err != nil {
		t.Fatalf("failed to create test bot: %v", err)
	}
	ft.botInstance = b
	return ft
}

func (ft *fakeTelegram) getCalls() []apiCall {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	out := make([]apiCall, len(ft.calls))
	copy(out, ft.calls)
	return out
}

func (ft *fakeTelegram) lastCall() apiCall {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	if len(ft.calls) == 0 {
		return apiCall{}
	}
	return ft.calls[len(ft.calls)-1]
}

type fakeDraftSaver struct {
	mu             sync.Mutex
	calls          int
	savedAlbum     *appmodels.Album
	savedTracks    []*appmodels.Track
	returnAlbumID  int
	returnInserted int
	returnErr      error
}

func (f *fakeDraftSaver) CreateAlbumWithTracks(_ context.Context, album *appmodels.Album, tracks []*appmodels.Track) (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.returnErr != nil {
		return 0, 0, f.returnErr
	}
	aCopy := *album
	f.savedAlbum = &aCopy
	f.savedTracks = make([]*appmodels.Track, len(tracks))
	for i, tr := range tracks {
		tCopy := *tr
		f.savedTracks[i] = &tCopy
	}
	inserted := f.returnInserted
	if inserted == 0 {
		inserted = len(tracks)
	}
	id := f.returnAlbumID
	if id == 0 {
		id = 1
	}
	return id, inserted, nil
}

func makeTextUpdate(chatID, userID int64, text string) *models.Update {
	var from *models.User
	if userID != 0 {
		from = &models.User{ID: userID}
	}
	return &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: chatID},
			From: from,
			Text: text,
		},
	}
}

func TestParseNewAlbumArgs(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantName   string
		wantArtist string
		wantYear   int16
		wantErr    error
	}{
		{
			name:       "full metadata",
			input:      "/newalbum Dark Side of the Moon | Pink Floyd | 1973",
			wantName:   "Dark Side of the Moon",
			wantArtist: "Pink Floyd",
			wantYear:   1973,
		},
		{
			name:       "bot mention command",
			input:      "/newalbum@kinda_music_bot Discovery | Daft Punk | 2001",
			wantName:   "Discovery",
			wantArtist: "Daft Punk",
			wantYear:   2001,
		},
		{
			name:       "name and artist only",
			input:      "/newalbum Discovery | Daft Punk",
			wantName:   "Discovery",
			wantArtist: "Daft Punk",
			wantYear:   0,
		},
		{
			name:       "name only",
			input:      "/newalbum Random Access Memories",
			wantName:   "Random Access Memories",
			wantArtist: "",
			wantYear:   0,
		},
		{
			name:       "empty artist with year",
			input:      "/newalbum Untitled |   | 2024",
			wantName:   "Untitled",
			wantArtist: "",
			wantYear:   2024,
		},
		{
			name:    "missing args",
			input:   "/newalbum",
			wantErr: errMissingAlbumName,
		},
		{
			name:    "whitespace only args",
			input:   "/newalbum    ",
			wantErr: errMissingAlbumName,
		},
		{
			name:    "empty name before pipe",
			input:   "/newalbum  | Artist | 2024",
			wantErr: errMissingAlbumName,
		},
		{
			name:    "non-numeric year",
			input:   "/newalbum Album | Artist | two-thousand",
			wantErr: errInvalidYear,
		},
		{
			name:    "negative year",
			input:   "/newalbum Album | Artist | -10",
			wantErr: errInvalidYear,
		},
		{
			name:    "overflow int16 year",
			input:   "/newalbum Album | Artist | 99999",
			wantErr: errInvalidYear,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name, artist, year, err := parseNewAlbumArgs(tc.input)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected error %v, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if name != tc.wantName || artist != tc.wantArtist || year != tc.wantYear {
				t.Fatalf("got (%q, %q, %d), want (%q, %q, %d)", name, artist, year, tc.wantName, tc.wantArtist, tc.wantYear)
			}
		})
	}
}

func TestDraftSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	ft := newFakeTelegram(t)
	saver := &fakeDraftSaver{returnAlbumID: 77}
	h := NewAlbumHandlerWithDraftSaver(nil, saver, 0)

	chatID := int64(500)
	userID := int64(10)

	// 1. Start draft without artist (should infer from first track).
	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, userID, "/newalbum Mezzanine | | 1998"))
	if last := ft.lastCall(); last.Method != "sendMessage" || !strings.Contains(last.Fields["text"], "Tracks: 0") {
		t.Fatalf("expected initial status message, got %+v", last)
	}

	// 2. Starting a second draft while active is rejected.
	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, userID, "/newalbum Another"))
	if last := ft.lastCall(); last.Method != "sendMessage" || !strings.Contains(last.Fields["text"], "/done") {
		t.Fatalf("expected active draft warning, got %+v", last)
	}

	// 3. /done with 0 tracks keeps draft open.
	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, userID, "/done"))
	if last := ft.lastCall(); !strings.Contains(last.Fields["text"], "0 tracks") {
		t.Fatalf("expected 0 tracks warning, got %+v", last)
	}
	if saver.calls != 0 {
		t.Fatalf("expected 0 save calls, got %d", saver.calls)
	}

	// 4. Forward first audio (inferred artist + normal title/filename).
	audio1 := &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: chatID},
			From: &models.User{ID: userID},
			Audio: &models.Audio{
				FileID:       "audio_fid_1",
				FileUniqueID: "uniq_1",
				Title:        "Angel",
				Performer:    "Massive Attack",
				FileName:     "01-angel.mp3",
				Duration:     379,
			},
		},
	}
	if !h.HandleDraftMedia(ctx, ft.botInstance, audio1) {
		t.Fatal("expected audio1 to be handled")
	}
	if last := ft.lastCall(); last.Method != "editMessageText" || !strings.Contains(last.Fields["text"], "Tracks: 1") || !strings.Contains(last.Fields["text"], "Massive Attack") {
		t.Fatalf("expected edited status with 1 track and inferred artist, got %+v", last)
	}

	// 5. Forward second audio with missing Title & FileName -> fallback to "Track 2" & sanitized filename.
	audio2 := &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: chatID},
			From: &models.User{ID: userID},
			Audio: &models.Audio{
				FileID:       "audio_fid_2",
				FileUniqueID: "uniq_2",
				Duration:     240,
			},
		},
	}
	if !h.HandleDraftMedia(ctx, ft.botInstance, audio2) {
		t.Fatal("expected audio2 to be handled")
	}

	// 6. Forward third audio with Title empty but FileName set -> fallback Title = basename without ext.
	audio3 := &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: chatID},
			From: &models.User{ID: userID},
			Audio: &models.Audio{
				FileID:       "audio_fid_3",
				FileUniqueID: "uniq_3",
				FileName:     "03 - Teardrop.mp3",
				Duration:     330,
			},
		},
	}
	if !h.HandleDraftMedia(ctx, ft.botInstance, audio3) {
		t.Fatal("expected audio3 to be handled")
	}

	// 7. Forward photo cover (should select largest photo).
	photoUpdate := &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: chatID},
			From: &models.User{ID: userID},
			Photo: []models.PhotoSize{
				{FileID: "small_photo", Width: 90, Height: 90},
				{FileID: "medium_photo", Width: 320, Height: 320},
				{FileID: "large_photo", Width: 1280, Height: 1280},
			},
		},
	}
	if !h.HandleDraftMedia(ctx, ft.botInstance, photoUpdate) {
		t.Fatal("expected photo to be handled")
	}
	if last := ft.lastCall(); last.Method != "editMessageText" || !strings.Contains(last.Fields["text"], "Cover: set (photo)") {
		t.Fatalf("expected status with photo cover, got %+v", last)
	}

	// 8. Finish with /done.
	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, userID, "/done"))
	if saver.calls != 1 {
		t.Fatalf("expected 1 save call, got %d", saver.calls)
	}
	if saver.savedAlbum.Name != "Mezzanine" || saver.savedAlbum.Artist != "Massive Attack" || saver.savedAlbum.Year != 1998 {
		t.Fatalf("unexpected saved album: %+v", saver.savedAlbum)
	}
	if saver.savedAlbum.CoverFileID != "photo:large_photo" {
		t.Fatalf("expected cover 'photo:large_photo', got %q", saver.savedAlbum.CoverFileID)
	}
	if len(saver.savedTracks) != 3 {
		t.Fatalf("expected 3 tracks, got %d", len(saver.savedTracks))
	}
	if saver.savedTracks[0].Title != "Angel" || saver.savedTracks[0].Duration != 379*time.Second || saver.savedTracks[0].Filename != "01-angel.mp3" {
		t.Fatalf("unexpected track 0: %+v", saver.savedTracks[0])
	}
	if saver.savedTracks[1].Title != "Track 2" || saver.savedTracks[1].Artist != "Massive Attack" || saver.savedTracks[1].Filename != "Track 2.mp3" {
		t.Fatalf("unexpected track 1: %+v", saver.savedTracks[1])
	}
	if saver.savedTracks[2].Title != "03 - Teardrop" || saver.savedTracks[2].Filename != "03 - Teardrop.mp3" {
		t.Fatalf("unexpected track 2: %+v", saver.savedTracks[2])
	}

	// 9. Draft should be cleared after /done.
	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, userID, "/done"))
	if last := ft.lastCall(); !strings.Contains(last.Fields["text"], "No active album draft") {
		t.Fatalf("expected no active draft message after completion, got %+v", last)
	}
}

func TestDraftDeduplication(t *testing.T) {
	ctx := context.Background()
	ft := newFakeTelegram(t)
	saver := &fakeDraftSaver{}
	h := NewAlbumHandlerWithDraftSaver(nil, saver, 0)

	chatID := int64(501)
	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/newalbum Dedup Album | Artist"))

	// Same FileUniqueID twice
	for i := 0; i < 2; i++ {
		h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
			Message: &models.Message{
				Chat: models.Chat{ID: chatID},
				From: &models.User{ID: 1},
				Audio: &models.Audio{
					FileID:       fmt.Sprintf("fid_%d", i),
					FileUniqueID: "same_unique",
					Title:        "Dup Track",
				},
			},
		})
	}

	// Empty FileUniqueID, same FileID twice
	for i := 0; i < 2; i++ {
		h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
			Message: &models.Message{
				Chat: models.Chat{ID: chatID},
				From: &models.User{ID: 1},
				Audio: &models.Audio{
					FileID: "same_fid",
					Title:  "Dup By FileID",
				},
			},
		})
	}

	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/done"))
	if len(saver.savedTracks) != 2 {
		t.Fatalf("expected 2 unique tracks, got %d", len(saver.savedTracks))
	}
}

func TestDraftCoverPhotoVsDocument(t *testing.T) {
	ctx := context.Background()
	ft := newFakeTelegram(t)
	saver := &fakeDraftSaver{}
	h := NewAlbumHandlerWithDraftSaver(nil, saver, 0)

	chatID := int64(502)
	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/newalbum Cover Test | Artist"))

	// Add 1 track
	h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
		Message: &models.Message{
			Chat:  models.Chat{ID: chatID},
			From:  &models.User{ID: 1},
			Audio: &models.Audio{FileID: "a1", FileUniqueID: "u1", Title: "T1"},
		},
	})

	// Non-image document should be ignored
	nonImg := &models.Update{
		Message: &models.Message{
			Chat:     models.Chat{ID: chatID},
			From:     &models.User{ID: 1},
			Document: &models.Document{FileID: "pdf_1", MimeType: "application/pdf"},
		},
	}
	if h.HandleDraftMedia(ctx, ft.botInstance, nonImg) {
		t.Fatal("expected non-image document to be ignored")
	}

	// Photo sets photo: prefix
	h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
		Message: &models.Message{
			Chat:  models.Chat{ID: chatID},
			From:  &models.User{ID: 1},
			Photo: []models.PhotoSize{{FileID: "p_small"}, {FileID: "p_big"}},
		},
	})

	// Image document overwrites with raw file_id (no prefix, matching CLI)
	if !h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
		Message: &models.Message{
			Chat:     models.Chat{ID: chatID},
			From:     &models.User{ID: 1},
			Document: &models.Document{FileID: "doc_cover_123", MimeType: "image/jpeg"},
		},
	}) {
		t.Fatal("expected image document to be handled")
	}

	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/done"))
	if saver.savedAlbum.CoverFileID != "doc_cover_123" {
		t.Fatalf("expected raw document cover 'doc_cover_123', got %q", saver.savedAlbum.CoverFileID)
	}
}

func TestDraftCancel(t *testing.T) {
	ctx := context.Background()
	ft := newFakeTelegram(t)
	h := NewAlbumHandlerWithDraftSaver(nil, &fakeDraftSaver{}, 0)
	chatID := int64(503)

	// Cancel when no draft active
	h.HandleCancel(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/cancel"))
	if last := ft.lastCall(); !strings.Contains(last.Fields["text"], "No active album draft") {
		t.Fatalf("expected no active draft message, got %+v", last)
	}

	// Start draft and cancel it
	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/newalbum Temp Album"))
	h.HandleCancel(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/cancel"))
	if last := ft.lastCall(); !strings.Contains(last.Fields["text"], "Cancelled") {
		t.Fatalf("expected cancellation confirmation, got %+v", last)
	}

	// Media after cancel is not consumed
	if h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
		Message: &models.Message{
			Chat:  models.Chat{ID: chatID},
			From:  &models.User{ID: 1},
			Audio: &models.Audio{FileID: "a1", FileUniqueID: "u1"},
		},
	}) {
		t.Fatal("expected media after cancel to return false")
	}
}

func TestDraftSaveErrorKeepsDraftOpen(t *testing.T) {
	ctx := context.Background()
	ft := newFakeTelegram(t)
	saver := &fakeDraftSaver{returnErr: errors.New("db unavailable")}
	h := NewAlbumHandlerWithDraftSaver(nil, saver, 0)
	chatID := int64(504)

	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/newalbum Retry Album | Artist"))
	h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
		Message: &models.Message{
			Chat:  models.Chat{ID: chatID},
			From:  &models.User{ID: 1},
			Audio: &models.Audio{FileID: "a1", FileUniqueID: "u1", Title: "Song"},
		},
	})

	// First /done fails
	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/done"))
	if last := ft.lastCall(); !strings.Contains(last.Fields["text"], "Failed to save album") {
		t.Fatalf("expected failure reply, got %+v", last)
	}

	// Retry /done succeeds once DB recovers
	saver.returnErr = nil
	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/done"))
	if saver.savedAlbum == nil || saver.savedAlbum.Name != "Retry Album" {
		t.Fatalf("expected retry save to succeed, got %+v", saver.savedAlbum)
	}
}

func TestDraftAdminAuth(t *testing.T) {
	ctx := context.Background()
	ft := newFakeTelegram(t)
	saver := &fakeDraftSaver{}
	const adminID int64 = 42
	h := NewAlbumHandlerWithDraftSaver(nil, saver, adminID)
	chatID := int64(505)

	// Unauthorized user cannot start draft
	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, 99, "/newalbum Secret"))
	if last := ft.lastCall(); !strings.Contains(last.Fields["text"], "not authorized") {
		t.Fatalf("expected denial reply, got %+v", last)
	}

	// Nil From cannot start draft
	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, 0, "/newalbum Secret"))
	if last := ft.lastCall(); !strings.Contains(last.Fields["text"], "not authorized") {
		t.Fatalf("expected denial reply for nil From, got %+v", last)
	}

	// Admin starts draft
	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, adminID, "/newalbum Admin Album | Admin"))

	// Unauthorized user cannot add media, save, or cancel
	if h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
		Message: &models.Message{
			Chat:  models.Chat{ID: chatID},
			From:  &models.User{ID: 99},
			Audio: &models.Audio{FileID: "bad", FileUniqueID: "bad_u"},
		},
	}) {
		t.Fatal("expected unauthorized media to be ignored")
	}

	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, 99, "/done"))
	h.HandleCancel(ctx, ft.botInstance, makeTextUpdate(chatID, 99, "/cancel"))
	if saver.calls != 0 {
		t.Fatalf("expected 0 saves from unauthorized user, got %d", saver.calls)
	}

	// Admin adds track and saves
	if !h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
		Message: &models.Message{
			Chat:  models.Chat{ID: chatID},
			From:  &models.User{ID: adminID},
			Audio: &models.Audio{FileID: "good", FileUniqueID: "good_u", Title: "Valid"},
		},
	}) {
		t.Fatal("expected admin media to be accepted")
	}
	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, adminID, "/done"))
	if saver.calls != 1 || len(saver.savedTracks) != 1 || saver.savedTracks[0].FileID != "good" {
		t.Fatalf("expected admin save with 1 track, got calls=%d tracks=%+v", saver.calls, saver.savedTracks)
	}
}

func TestDraftConcurrentTrackAdditions(t *testing.T) {
	ctx := context.Background()
	ft := newFakeTelegram(t)
	saver := &fakeDraftSaver{}
	h := NewAlbumHandlerWithDraftSaver(nil, saver, 0)
	chatID := int64(506)

	h.HandleNewAlbum(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/newalbum Concurrent Album | Band | 2025"))

	const uniqueTracks = 25
	var wg sync.WaitGroup
	// Send each track twice concurrently to exercise both locking and deduplication under -race.
	for i := 0; i < uniqueTracks*2; i++ {
		idx := i % uniqueTracks
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			h.HandleDraftMedia(ctx, ft.botInstance, &models.Update{
				Message: &models.Message{
					Chat: models.Chat{ID: chatID},
					From: &models.User{ID: 1},
					Audio: &models.Audio{
						FileID:       fmt.Sprintf("fid_%d", n),
						FileUniqueID: fmt.Sprintf("uid_%d", n),
						Title:        fmt.Sprintf("Track %d", n),
						Duration:     180,
					},
				},
			})
		}(idx)
	}
	wg.Wait()

	h.HandleDone(ctx, ft.botInstance, makeTextUpdate(chatID, 1, "/done"))
	if saver.calls != 1 {
		t.Fatalf("expected 1 save call, got %d", saver.calls)
	}
	if len(saver.savedTracks) != uniqueTracks {
		t.Fatalf("expected %d unique tracks, got %d", uniqueTracks, len(saver.savedTracks))
	}
}

func TestCoverHelpersAndCardRendering(t *testing.T) {
	// parseCoverFileID
	if id, isPhoto := parseCoverFileID("photo:AgACAgIAAxk"); !isPhoto || id != "AgACAgIAAxk" {
		t.Fatalf("expected photo cover, got id=%q isPhoto=%v", id, isPhoto)
	}
	if id, isPhoto := parseCoverFileID("BQACAgIAAxk"); isPhoto || id != "BQACAgIAAxk" {
		t.Fatalf("expected document cover, got id=%q isPhoto=%v", id, isPhoto)
	}

	// hasMediaCover
	if hasMediaCover(nil) {
		t.Fatal("expected nil message to have no media cover")
	}
	if hasMediaCover(&models.Message{Text: "hello"}) {
		t.Fatal("expected text message to have no media cover")
	}
	if !hasMediaCover(&models.Message{Document: &models.Document{FileID: "d1"}}) {
		t.Fatal("expected document message to have media cover")
	}
	if !hasMediaCover(&models.Message{Photo: []models.PhotoSize{{FileID: "p1"}}}) {
		t.Fatal("expected photo message to have media cover")
	}

	// sendAlbumCard dispatches sendPhoto, sendDocument, or sendMessage
	ctx := context.Background()
	ft := newFakeTelegram(t)

	sendAlbumCard(ctx, ft.botInstance, 10, &appmodels.Album{
		ID: 1, Name: "Photo Album", Artist: "Artist", Year: 2024, CoverFileID: "photo:p_123",
	}, "⬅️ Back")
	if last := ft.lastCall(); last.Method != "sendPhoto" || last.Fields["photo"] != "p_123" {
		t.Fatalf("expected sendPhoto with 'p_123', got %+v", last)
	}

	sendAlbumCard(ctx, ft.botInstance, 10, &appmodels.Album{
		ID: 2, Name: "Doc Album", Artist: "Artist", Year: 2024, CoverFileID: "doc_456",
	}, "⬅️ Back")
	if last := ft.lastCall(); last.Method != "sendDocument" || last.Fields["document"] != "doc_456" {
		t.Fatalf("expected sendDocument with 'doc_456', got %+v", last)
	}

	sendAlbumCard(ctx, ft.botInstance, 10, &appmodels.Album{
		ID: 3, Name: "Text Album", Artist: "Artist", Year: 2024,
	}, "⬅️ Back")
	if last := ft.lastCall(); last.Method != "sendMessage" || !strings.Contains(last.Fields["text"], "Text Album") {
		t.Fatalf("expected sendMessage for coverless album, got %+v", last)
	}
}
