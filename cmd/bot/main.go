package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"

	"github.com/go-telegram/bot"
	mybot "github.com/s2gamb/music/internal/bot" // Your internal logic
	"github.com/s2gamb/music/internal/db"        // Your db package
)

func main() {
	token := os.Getenv("BOT_TOKEN")
	dbURL := os.Getenv("DATABASE_URL")
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	if token == "" || dbURL == "" {
		log.Fatal("BOT_TOKEN and DATABASE_URL env variables are required")
	}

	var adminUserID int64
	if adminIDStr := os.Getenv("ADMIN_USER_ID"); adminIDStr != "" {
		parsed, err := strconv.ParseInt(adminIDStr, 10, 64)
		if err != nil {
			log.Fatalf("Invalid ADMIN_USER_ID %q: %v", adminIDStr, err)
		}
		adminUserID = parsed
	}
	if adminUserID == 0 {
		log.Printf("WARNING: ADMIN_USER_ID is not set; any user can create albums via /newalbum")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	// 1. Initialize DB Repository
	repo, err := db.NewRepository(ctx, dbURL)
	if err != nil {
		log.Fatalf("Failed to connect to DB: %v", err)
	}
	defer repo.Close(ctx)

	// 2. Initialize Handler with dependency
	handler := mybot.NewHandler(repo, adminUserID)

	// 3. Setup Bot
	b, err := bot.New(token, bot.WithDefaultHandler(handler.HandleDefault))
	if err != nil {
		log.Fatal(err)
	}

	// Register handlers explicitly
	b.RegisterHandler(bot.HandlerTypeMessageText, "start", bot.MatchTypeCommand, handler.Start)
	b.RegisterHandler(bot.HandlerTypeMessageText, "newalbum", bot.MatchTypeCommand, handler.NewAlbum)
	b.RegisterHandler(bot.HandlerTypeMessageText, "done", bot.MatchTypeCommand, handler.Done)
	b.RegisterHandler(bot.HandlerTypeMessageText, "cancel", bot.MatchTypeCommand, handler.Cancel)
	b.RegisterHandler(bot.HandlerTypeMessageText, "", bot.MatchTypePrefix, handler.Handle)
	b.RegisterHandler(bot.HandlerTypeCallbackQueryData, "select_", bot.MatchTypePrefix, handler.HandleSelectCallback)
	b.RegisterHandler(bot.HandlerTypeCallbackQueryData, "all_", bot.MatchTypePrefix, handler.HandleAllCallback)
	b.RegisterHandler(bot.HandlerTypeCallbackQueryData, "list_", bot.MatchTypePrefix, handler.HandlePlaylistCallback)
	b.RegisterHandler(bot.HandlerTypeCallbackQueryData, "back_", bot.MatchTypePrefix, handler.HandleBackCallback)
	b.RegisterHandler(bot.HandlerTypeCallbackQueryData, "menu", bot.MatchTypeExact, handler.HandleMenuCallback)
	b.RegisterHandler(bot.HandlerTypeCallbackQueryData, "play_", bot.MatchTypePrefix, handler.HandlePlayTrackCallback)
	b.RegisterHandler(bot.HandlerTypeCallbackQueryData, "share_", bot.MatchTypePrefix, handler.HandleShareCallback)

	go func() {
		log.Printf("Starting bot server on port %s...", port)
		log.Fatal(http.ListenAndServe(":"+port, b.WebhookHandler()))
	}()

	log.Printf("Bot listening...")

	b.StartWebhook(ctx)
}
