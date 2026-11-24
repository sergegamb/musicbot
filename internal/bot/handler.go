package bot

import (
	"context"
	"log"
	"strconv"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/music/internal/bot/albums"
	"github.com/s2gamb/music/internal/db"
)

type Handler struct {
	repo         *db.Repository
	albumHandler *albums.AlbumHandler
}

func NewHandler(repo *db.Repository, adminUserID int64) *Handler {
	return &Handler{
		repo:         repo,
		albumHandler: albums.NewAlbumHandler(repo, adminUserID),
	}
}

// Start command handler
func (h *Handler) Start(ctx context.Context, b *bot.Bot, update *models.Update) {
	if update == nil || update.Message == nil {
		return
	}
	// Parse command arguments: "/start album_123" -> ["album_123"]
	text := update.Message.Text
	parts := strings.Fields(text)
	var args []string
	if len(parts) > 1 {
		args = parts[1:]
	}

	if len(args) > 0 && strings.HasPrefix(args[0], "album_") {
		albumIDStr := strings.TrimPrefix(args[0], "album_")
		albumID, err := strconv.Atoi(albumIDStr)
		if err == nil {
			h.albumHandler.ShowAlbumDirectly(ctx, b, update.Message.Chat.ID, albumID)
			return
		}
	}
	h.albumHandler.ShowAlbums(ctx, b, update.Message.Chat.ID)
}

func (h *Handler) NewAlbum(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleNewAlbum(ctx, b, update)
}

func (h *Handler) Done(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleDone(ctx, b, update)
}

func (h *Handler) Cancel(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleCancel(ctx, b, update)
}

// HandleDefault handles non-text updates (such as forwarded audio, photos, and image documents)
// as well as any unmatched updates.
func (h *Handler) HandleDefault(ctx context.Context, b *bot.Bot, update *models.Update) {
	if update == nil || update.Message == nil {
		return
	}
	if h.albumHandler.HandleDraftMedia(ctx, b, update) {
		return
	}
	if update.Message.Text != "" {
		h.Handle(ctx, b, update)
	}
}

// Handle handles general text messages
func (h *Handler) Handle(ctx context.Context, b *bot.Bot, update *models.Update) {
	if update == nil || update.Message == nil {
		return
	}
	log.Printf("Received message: %s", update.Message.Text)
	_, err := b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: update.Message.Chat.ID,
		Text:   "Эхо: " + update.Message.Text,
	})
	if err != nil {
		log.Printf("Error sending message: %v", err)
	}
}

func (h *Handler) HandleSelectCallback(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleCallbackSelect(ctx, b, update)
}

func (h *Handler) HandleAllCallback(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleCallbackAll(ctx, b, update)
}

func (h *Handler) HandlePlaylistCallback(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleCallbackPlaylist(ctx, b, update)
}

func (h *Handler) HandleMenuCallback(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleCallbackBackToMenu(ctx, b, update)
}

func (h *Handler) HandlePlayTrackCallback(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleCallbackPlayTrack(ctx, b, update)
}

func (h *Handler) HandleBackCallback(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleCallbackBack(ctx, b, update)
}

func (h *Handler) HandleShareCallback(ctx context.Context, b *bot.Bot, update *models.Update) {
	h.albumHandler.HandleCallbackShare(ctx, b, update)
}
