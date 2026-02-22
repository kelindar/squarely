package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/joho/godotenv"

	"github.com/kelindar/squarely/internal/bitmap"
	"github.com/kelindar/squarely/internal/imagen"
	"github.com/kelindar/squarely/internal/server"
	"github.com/kelindar/squarely/internal/storage"
)

func main() {
	// Attempt to load .env if present
	_ = godotenv.Load()

	ctx := context.Background()

	// Ensure data directory exists
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "./data"
	}
	os.MkdirAll(dataDir, 0755)

	// Initialize Storage
	store, err := storage.NewStore(dataDir)
	if err != nil {
		log.Fatalf("failed to init storage: %v", err)
	}
	defer store.Close()

	// Initialize Gemini Client
	ai, err := imagen.NewClient()
	if err != nil {
		log.Fatalf("failed to init gemini client: %v", err)
	}

	// Initialize SpriteFusion Snapper
	snapper, err := bitmap.NewSnapper(ctx)
	if err != nil {
		log.Printf("Warning: failed to init wazero snapper: %v. Generation will skip snapping.", err)
		snapper = nil
	} else {
		defer snapper.Close(ctx)
	}

	// Initialize Web Server
	srv := server.New(store, ai, snapper, dataDir)
	
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}

	fmt.Println("Starting Ultima Art Generator...")
	if err := srv.Start(addr); err != nil {
		log.Fatalf("server died: %v", err)
	}
}
