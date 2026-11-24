package albums

import (
	"context"
	"log"
	"strconv"
	"strings"
	"sync"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/music/internal/db"
	appmodels "github.com/s2gamb/music/internal/models"
)

const photoCoverPrefix = "photo:"

// DraftSaver persists a drafted album and its tracks atomically.
type DraftSaver interface {
	CreateAlbumWithTracks(ctx context.Context, album *appmodels.Album, tracks []*appmodels.Track) (albumID int, insertedTracks int, err error)
}

type AlbumHandler struct {
	repo        *db.Repository
	draftSaver  DraftSaver
	adminUserID int64
	draftMu     sync.Mutex
	drafts      map[int64]*AlbumDraft
}

func NewAlbumHandler(repo *db.Repository, adminUserID int64) *AlbumHandler {
	var saver DraftSaver
	if repo != nil {
		if s, ok := any(repo).(DraftSaver); ok {
			saver = s
		}
	}
	return NewAlbumHandlerWithDraftSaver(repo, saver, adminUserID)
}

func NewAlbumHandlerWithDraftSaver(repo *db.Repository, saver DraftSaver, adminUserID int64) *AlbumHandler {
	return &AlbumHandler{
		repo:        repo,
		draftSaver:  saver,
		adminUserID: adminUserID,
		drafts:      make(map[int64]*AlbumDraft),
	}
}

func parseCoverFileID(coverFileID string) (fileID string, isPhoto bool) {
	if strings.HasPrefix(coverFileID, photoCoverPrefix) {
		return strings.TrimPrefix(coverFileID, photoCoverPrefix), true
	}
	return coverFileID, false
}

func hasMediaCover(msg *models.Message) bool {
	return msg != nil && (msg.Document != nil || len(msg.Photo) > 0)
}

func sendAlbumCard(ctx context.Context, b *bot.Bot, chatID int64, album *appmodels.Album, backText string) {
	caption := album.Name + " - " + album.Artist + "\nYear: " + strconv.Itoa(int(album.Year))
	replyMarkup := &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{{Text: "▶️ Play All", CallbackData: "all_" + strconv.Itoa(album.ID)}},
			{{Text: "📜 Playlist", CallbackData: "list_" + strconv.Itoa(album.ID)}},
			{{Text: "🔗 Share", CallbackData: "share_" + strconv.Itoa(album.ID)}},
			{{Text: backText, CallbackData: "menu"}},
		},
	}

	if album.CoverFileID != "" {
		fileID, isPhoto := parseCoverFileID(album.CoverFileID)
		if isPhoto {
			b.SendPhoto(ctx, &bot.SendPhotoParams{
				ChatID:      chatID,
				Photo:       &models.InputFileString{Data: fileID},
				Caption:     caption,
				ReplyMarkup: replyMarkup,
			})
		} else {
			b.SendDocument(ctx, &bot.SendDocumentParams{
				ChatID:      chatID,
				Document:    &models.InputFileString{Data: fileID},
				Caption:     caption,
				ReplyMarkup: replyMarkup,
			})
		}
	} else {
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID:      chatID,
			Text:        caption,
			ReplyMarkup: replyMarkup,
		})
	}
}

func (h *AlbumHandler) HandleCallbackSelect(ctx context.Context, b *bot.Bot, update *models.Update) {
	albumID, err := strconv.Atoi(update.CallbackQuery.Data[len("select_"):])
	if err != nil {
		log.Printf("Error parsing album ID: %v", err)
		return
	}

	album, err := h.repo.GetAlbumByID(ctx, albumID)
	if err != nil || album == nil {
		log.Printf("Error fetching album: %v", err)
		b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            "Album not found.",
		})
		return
	}

	b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: update.CallbackQuery.ID})

	// Delete the album list message
	b.DeleteMessage(ctx, &bot.DeleteMessageParams{
		ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
		MessageID: update.CallbackQuery.Message.Message.ID,
	})

	// Send the album photo, document, or text message
	sendAlbumCard(ctx, b, update.CallbackQuery.Message.Message.Chat.ID, album, "⬅️ Back to Albums")
}

func (h *AlbumHandler) HandleCallbackBackToMenu(ctx context.Context, b *bot.Bot, update *models.Update) {
	// Delete the album photo message
	b.DeleteMessage(ctx, &bot.DeleteMessageParams{
		ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
		MessageID: update.CallbackQuery.Message.Message.ID,
	})

	// Resend the main menu
	h.ShowAlbums(ctx, b, update.CallbackQuery.Message.Message.Chat.ID)
}

func (h *AlbumHandler) HandleCallbackAll(ctx context.Context, b *bot.Bot, update *models.Update) {
	albumID, err := strconv.Atoi(update.CallbackQuery.Data[len("all_"):])
	if err != nil {
		return
	}

	tracks, err := h.repo.GetTracksByAlbumID(ctx, albumID)
	if err != nil || len(tracks) == 0 {
		b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            "No tracks found.",
		})
		return
	}

	b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: update.CallbackQuery.ID, Text: "Sending tracks..."})

	for _, track := range tracks {
		b.SendAudio(ctx, &bot.SendAudioParams{
			ChatID: update.CallbackQuery.Message.Message.Chat.ID,
			Audio:  &models.InputFileString{Data: track.FileID},
			Title:  track.Title,
		})
	}
}

func (h *AlbumHandler) HandleCallbackPlayTrack(ctx context.Context, b *bot.Bot, update *models.Update) {
	trackID, err := strconv.Atoi(update.CallbackQuery.Data[len("play_"):])
	if err != nil {
		return
	}

	track, err := h.repo.GetTrackByID(ctx, trackID)
	if err != nil || track == nil {
		b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: update.CallbackQuery.ID, Text: "Track not found."})
		return
	}

	b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: update.CallbackQuery.ID, Text: "Sending " + track.Title})

	b.SendAudio(ctx, &bot.SendAudioParams{
		ChatID: update.CallbackQuery.Message.Message.Chat.ID,
		Audio:  &models.InputFileString{Data: track.FileID},
		Title:  track.Title,
	})
}

func (h *AlbumHandler) HandleCallbackPlaylist(ctx context.Context, b *bot.Bot, update *models.Update) {
	albumID, err := strconv.Atoi(update.CallbackQuery.Data[len("list_"):])
	if err != nil {
		return
	}

	tracks, err := h.repo.GetTracksByAlbumID(ctx, albumID)
	if err != nil || len(tracks) == 0 {
		b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: update.CallbackQuery.ID, Text: "No tracks found."})
		return
	}

	var keyboard [][]models.InlineKeyboardButton
	for _, track := range tracks {
		keyboard = append(keyboard, []models.InlineKeyboardButton{{
			Text:         track.Title,
			CallbackData: "play_" + strconv.Itoa(track.ID),
		}})
	}

	// Add Back button
	keyboard = append(keyboard, []models.InlineKeyboardButton{
		{Text: "🔙 Back", CallbackData: "back_" + strconv.Itoa(albumID)},
	})

	// Edit caption or text to indicate it's a playlist
	if hasMediaCover(update.CallbackQuery.Message.Message) {
		b.EditMessageCaption(ctx, &bot.EditMessageCaptionParams{
			ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
			MessageID: update.CallbackQuery.Message.Message.ID,
			Caption:   "Select a track:",
		})
	} else {
		b.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
			MessageID: update.CallbackQuery.Message.Message.ID,
			Text:      "Select a track:",
		})
	}

	b.EditMessageReplyMarkup(ctx, &bot.EditMessageReplyMarkupParams{
		ChatID:      update.CallbackQuery.Message.Message.Chat.ID,
		MessageID:   update.CallbackQuery.Message.Message.ID,
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: keyboard},
	})
}

func (h *AlbumHandler) HandleCallbackBack(ctx context.Context, b *bot.Bot, update *models.Update) {
	albumID, err := strconv.Atoi(update.CallbackQuery.Data[len("back_"):])
	if err != nil {
		return
	}

	album, err := h.repo.GetAlbumByID(ctx, albumID)
	if err != nil || album == nil {
		return
	}

	caption := album.Name + " - " + album.Artist + "\nYear: " + strconv.Itoa(int(album.Year))
	if hasMediaCover(update.CallbackQuery.Message.Message) {
		b.EditMessageCaption(ctx, &bot.EditMessageCaptionParams{
			ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
			MessageID: update.CallbackQuery.Message.Message.ID,
			Caption:   caption,
		})
	} else {
		b.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
			MessageID: update.CallbackQuery.Message.Message.ID,
			Text:      caption,
		})
	}

	b.EditMessageReplyMarkup(ctx, &bot.EditMessageReplyMarkupParams{
		ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
		MessageID: update.CallbackQuery.Message.Message.ID,
		ReplyMarkup: &models.InlineKeyboardMarkup{
			InlineKeyboard: [][]models.InlineKeyboardButton{
				{{Text: "▶️ Play All", CallbackData: "all_" + strconv.Itoa(album.ID)}},
				{{Text: "📜 Playlist", CallbackData: "list_" + strconv.Itoa(album.ID)}},
				{{Text: "🔗 Share", CallbackData: "share_" + strconv.Itoa(album.ID)}},
				{{Text: "⬅️ Back", CallbackData: "menu"}},
			},
		},
	})
}

func (h *AlbumHandler) ShowAlbums(ctx context.Context, b *bot.Bot, chatID int64) {
	albums, err := h.repo.GetAllAlbums(ctx)
	if err != nil {
		log.Printf("Error fetching albums: %v", err)
		return
	}

	if len(albums) == 0 {
		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: chatID,
			Text:   "No albums found.",
		})
		return
	}

	var keyboard [][]models.InlineKeyboardButton
	for _, album := range albums {
		keyboard = append(keyboard, []models.InlineKeyboardButton{
			{
				Text:         album.Name + " - " + album.Artist,
				CallbackData: "select_" + strconv.Itoa(album.ID),
			},
		})
	}

	b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: chatID,
		Text:   "Choose an album:",
		ReplyMarkup: &models.InlineKeyboardMarkup{
			InlineKeyboard: keyboard,
		},
	})
}

func (h *AlbumHandler) HandleCallbackShare(ctx context.Context, b *bot.Bot, update *models.Update) {
	albumID, err := strconv.Atoi(update.CallbackQuery.Data[len("share_"):])
	if err != nil {
		return
	}

	link := "https://t.me/kinda_music_bot?start=album_" + strconv.Itoa(albumID)

	b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
		Text:      "Copy this link:\n`" + link + "`",
		ParseMode: "MarkdownV2",
	})
	b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
		CallbackQueryID: update.CallbackQuery.ID,
	})
}

func (h *AlbumHandler) ShowAlbumDirectly(ctx context.Context, b *bot.Bot, chatID int64, albumID int) {
	if h.repo == nil {
		return
	}
	album, err := h.repo.GetAlbumByID(ctx, albumID)
	if err != nil || album == nil {
		return
	}

	sendAlbumCard(ctx, b, chatID, album, "⬅️ Back")
}
