package albums

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	appmodels "github.com/s2gamb/music/internal/models"
)

const newAlbumUsage = "Usage: /newalbum Album Name | Artist | 2024\nArtist and Year are optional."

var (
	errMissingAlbumName = errors.New("missing album name")
	errInvalidYear      = errors.New("invalid year")
)

// AlbumDraft holds the in-progress album state for a single chat.
type AlbumDraft struct {
	ChatID          int64
	Name            string
	Artist          string
	Year            int16
	CoverFileID     string
	Tracks          []*appmodels.Track
	seenTrackIDs    map[string]struct{}
	StatusMessageID int
	saving          bool
}

func (h *AlbumHandler) isAuthorized(msg *models.Message) bool {
	if h.adminUserID == 0 {
		return true
	}
	return msg != nil && msg.From != nil && msg.From.ID == h.adminUserID
}

// parseNewAlbumArgs parses "/newalbum Name | Artist | Year" (also handling "/newalbum@bot ...").
func parseNewAlbumArgs(text string) (name string, artist string, year int16, err error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", "", 0, errMissingAlbumName
	}

	args := trimmed
	if strings.HasPrefix(trimmed, "/") {
		idx := strings.IndexFunc(trimmed, unicode.IsSpace)
		if idx == -1 {
			return "", "", 0, errMissingAlbumName
		}
		args = strings.TrimSpace(trimmed[idx:])
	}

	if args == "" {
		return "", "", 0, errMissingAlbumName
	}

	parts := strings.Split(args, "|")
	name = strings.TrimSpace(parts[0])
	if name == "" {
		return "", "", 0, errMissingAlbumName
	}

	if len(parts) >= 2 {
		artist = strings.TrimSpace(parts[1])
	}

	if len(parts) >= 3 {
		yearStr := strings.TrimSpace(parts[2])
		if yearStr != "" {
			parsed, parseErr := strconv.ParseInt(yearStr, 10, 16)
			if parseErr != nil || parsed < 0 {
				return "", "", 0, fmt.Errorf("%w: %q", errInvalidYear, yearStr)
			}
			year = int16(parsed)
		}
	}

	return name, artist, year, nil
}

func formatDraftStatus(draft *AlbumDraft) string {
	artist := draft.Artist
	if artist == "" {
		artist = "(auto from tracks)"
	}

	yearStr := "(not set)"
	if draft.Year != 0 {
		yearStr = strconv.Itoa(int(draft.Year))
	}

	coverStr := "none"
	if draft.CoverFileID != "" {
		if _, isPhoto := parseCoverFileID(draft.CoverFileID); isPhoto {
			coverStr = "set (photo)"
		} else {
			coverStr = "set (document)"
		}
	}

	return fmt.Sprintf(
		"📀 Album Draft\nAlbum: %s\nArtist: %s\nYear: %s\nTracks: %d\nCover: %s\n\nForward audio tracks and a cover image, then send /done to save or /cancel to discard.",
		draft.Name,
		artist,
		yearStr,
		len(draft.Tracks),
		coverStr,
	)
}

func sanitizeFilename(title string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(title) {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteByte('_')
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	res := strings.Trim(strings.TrimSpace(b.String()), "._")
	return res
}

func (h *AlbumHandler) updateStatusMessage(ctx context.Context, b *bot.Bot, chatID int64, statusMsgID int, text string) {
	if statusMsgID != 0 {
		_, err := b.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID:    chatID,
			MessageID: statusMsgID,
			Text:      text,
		})
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
			log.Printf("Error updating draft status message: %v", err)
		}
		return
	}

	sent, err := b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: chatID,
		Text:   text,
	})
	if err != nil {
		log.Printf("Error sending draft status message: %v", err)
		return
	}

	h.draftMu.Lock()
	if d, ok := h.drafts[chatID]; ok && d.StatusMessageID == 0 {
		d.StatusMessageID = sent.ID
	}
	h.draftMu.Unlock()
}

// HandleNewAlbum starts a new album draft session for the chat.
func (h *AlbumHandler) HandleNewAlbum(ctx context.Context, b *bot.Bot, update *models.Update) {
	if update == nil || update.Message == nil {
		return
	}
	chatID := update.Message.Chat.ID

	if !h.isAuthorized(update.Message) {
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "⛔ You are not authorized to create albums.",
		})
		return
	}

	h.draftMu.Lock()
	if existing, ok := h.drafts[chatID]; ok {
		existingName := existing.Name
		h.draftMu.Unlock()
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   fmt.Sprintf("You already have an active draft for \"%s\". Send /done to save it or /cancel to discard it.", existingName),
		})
		return
	}
	h.draftMu.Unlock()

	name, artist, year, err := parseNewAlbumArgs(update.Message.Text)
	if err != nil {
		reply := newAlbumUsage
		if errors.Is(err, errInvalidYear) {
			reply = fmt.Sprintf("Invalid year in arguments (%v).\n%s", err, newAlbumUsage)
		}
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   reply,
		})
		return
	}

	draft := &AlbumDraft{
		ChatID:       chatID,
		Name:         name,
		Artist:       artist,
		Year:         year,
		seenTrackIDs: make(map[string]struct{}),
	}
	statusText := formatDraftStatus(draft)

	h.draftMu.Lock()
	if existing, ok := h.drafts[chatID]; ok {
		existingName := existing.Name
		h.draftMu.Unlock()
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   fmt.Sprintf("You already have an active draft for \"%s\". Send /done to save it or /cancel to discard it.", existingName),
		})
		return
	}
	h.drafts[chatID] = draft
	h.draftMu.Unlock()

	sent, err := b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: chatID,
		Text:   statusText,
	})
	if err != nil {
		log.Printf("Error sending draft status message: %v", err)
		return
	}

	h.draftMu.Lock()
	if d, ok := h.drafts[chatID]; ok && d == draft {
		d.StatusMessageID = sent.ID
	}
	h.draftMu.Unlock()
}

// HandleDraftMedia processes audio, photo, and image document messages while a draft is active.
// It returns true if the message was handled as draft media.
func (h *AlbumHandler) HandleDraftMedia(ctx context.Context, b *bot.Bot, update *models.Update) bool {
	if update == nil || update.Message == nil {
		return false
	}
	msg := update.Message
	chatID := msg.Chat.ID

	if !h.isAuthorized(msg) {
		return false
	}

	isAudio := msg.Audio != nil
	isPhoto := len(msg.Photo) > 0
	isImageDoc := msg.Document != nil && strings.HasPrefix(msg.Document.MimeType, "image/")
	if !isAudio && !isPhoto && !isImageDoc {
		return false
	}

	h.draftMu.Lock()
	draft, ok := h.drafts[chatID]
	if !ok || draft.saving {
		h.draftMu.Unlock()
		return false
	}

	updated := false
	switch {
	case isAudio:
		audio := msg.Audio
		dedupKey := audio.FileUniqueID
		if dedupKey == "" {
			dedupKey = audio.FileID
		}
		if dedupKey != "" {
			if _, exists := draft.seenTrackIDs[dedupKey]; exists {
				h.draftMu.Unlock()
				return true
			}
			draft.seenTrackIDs[dedupKey] = struct{}{}
		}

		if draft.Artist == "" && strings.TrimSpace(audio.Performer) != "" {
			draft.Artist = strings.TrimSpace(audio.Performer)
		}

		trackNum := len(draft.Tracks) + 1
		title := strings.TrimSpace(audio.Title)
		if title == "" && audio.FileName != "" {
			title = strings.TrimSpace(strings.TrimSuffix(audio.FileName, filepath.Ext(audio.FileName)))
		}
		if title == "" {
			title = fmt.Sprintf("Track %d", trackNum)
		}

		artist := strings.TrimSpace(audio.Performer)
		if artist == "" {
			artist = draft.Artist
		}
		if artist == "" {
			artist = "Unknown Artist"
		}

		filename := strings.TrimSpace(audio.FileName)
		if filename == "" {
			if sanitized := sanitizeFilename(title); sanitized != "" {
				filename = sanitized + ".mp3"
			} else if audio.FileUniqueID != "" {
				filename = audio.FileUniqueID
			} else {
				filename = audio.FileID
			}
		}

		track := &appmodels.Track{
			Filename: filename,
			Title:    title,
			Artist:   artist,
			Album:    draft.Name,
			Duration: time.Duration(audio.Duration) * time.Second,
			FileID:   audio.FileID,
		}
		draft.Tracks = append(draft.Tracks, track)
		updated = true

	case isPhoto:
		largest := msg.Photo[len(msg.Photo)-1]
		draft.CoverFileID = photoCoverPrefix + largest.FileID
		updated = true

	case isImageDoc:
		draft.CoverFileID = msg.Document.FileID
		updated = true
	}

	statusMsgID := draft.StatusMessageID
	statusText := formatDraftStatus(draft)
	h.draftMu.Unlock()

	if updated {
		h.updateStatusMessage(ctx, b, chatID, statusMsgID, statusText)
	}
	return true
}

// HandleDone persists the active album draft and displays the created album card.
func (h *AlbumHandler) HandleDone(ctx context.Context, b *bot.Bot, update *models.Update) {
	if update == nil || update.Message == nil {
		return
	}
	chatID := update.Message.Chat.ID

	if !h.isAuthorized(update.Message) {
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "⛔ You are not authorized to save albums.",
		})
		return
	}

	h.draftMu.Lock()
	draft, ok := h.drafts[chatID]
	if !ok {
		h.draftMu.Unlock()
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "No active album draft. Start one with /newalbum Album Name | Artist | 2024",
		})
		return
	}

	if draft.saving {
		h.draftMu.Unlock()
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "Already saving this album, please wait...",
		})
		return
	}

	if len(draft.Tracks) == 0 {
		h.draftMu.Unlock()
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "Cannot save an album with 0 tracks. Forward at least 1 audio track first, or send /cancel to discard.",
		})
		return
	}

	if h.draftSaver == nil {
		h.draftMu.Unlock()
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "Album saving is not configured.",
		})
		return
	}

	draft.saving = true
	artist := draft.Artist
	if artist == "" {
		artist = "Unknown Artist"
	}
	album := &appmodels.Album{
		Name:        draft.Name,
		Artist:      artist,
		Year:        draft.Year,
		CoverFileID: draft.CoverFileID,
	}
	tracks := make([]*appmodels.Track, len(draft.Tracks))
	copy(tracks, draft.Tracks)
	h.draftMu.Unlock()

	albumID, insertedTracks, err := h.draftSaver.CreateAlbumWithTracks(ctx, album, tracks)
	if err != nil {
		h.draftMu.Lock()
		if d, exists := h.drafts[chatID]; exists && d == draft {
			d.saving = false
		}
		h.draftMu.Unlock()

		log.Printf("Error saving album draft: %v", err)
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   fmt.Sprintf("Failed to save album: %v", err),
		})
		return
	}

	h.draftMu.Lock()
	if d, exists := h.drafts[chatID]; exists && d == draft {
		delete(h.drafts, chatID)
	}
	h.draftMu.Unlock()

	b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: chatID,
		Text:   fmt.Sprintf("✅ Saved album \"%s\" (%d track(s)).", album.Name, insertedTracks),
	})

	h.ShowAlbumDirectly(ctx, b, chatID, albumID)
}

// HandleCancel discards the active album draft for the chat.
func (h *AlbumHandler) HandleCancel(ctx context.Context, b *bot.Bot, update *models.Update) {
	if update == nil || update.Message == nil {
		return
	}
	chatID := update.Message.Chat.ID

	if !h.isAuthorized(update.Message) {
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "⛔ You are not authorized to cancel albums.",
		})
		return
	}

	h.draftMu.Lock()
	draft, ok := h.drafts[chatID]
	if ok {
		delete(h.drafts, chatID)
	}
	h.draftMu.Unlock()

	if !ok {
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "No active album draft to cancel.",
		})
		return
	}

	b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: chatID,
		Text:   fmt.Sprintf("❌ Cancelled draft for \"%s\".", draft.Name),
	})
}
