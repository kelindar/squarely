package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/kelindar/squarely/internal/bitmap"
	"github.com/kelindar/squarely/internal/imagen"
	"github.com/kelindar/squarely/internal/server"
	"github.com/kelindar/squarely/internal/storage"
)

// App is the main application struct bound to the Wails runtime.
type App struct {
	ctx     context.Context
	store   *storage.Store
	ai      *imagen.Client
	snapper *bitmap.Snapper
	srv     *server.Server
	dataDir string
	ready   chan struct{} // closed when startup completes
}

// NewApp creates a new App. Heavy initialization is deferred to startup().
func NewApp() *App {
	return &App{
		ready: make(chan struct{}),
	}
}

// Handler returns the HTTP handler. Blocks until startup() completes.
func (a *App) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Wait for startup to finish
		<-a.ready

		if a.srv != nil {
			a.srv.Handler().ServeHTTP(w, r)
			return
		}
		http.Error(w, "App failed to initialize", http.StatusInternalServerError)
	})
}

// startup is called when the Wails app starts. All heavy init happens here.
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	defer close(a.ready) // unblock Handler

	// Change working directory to the executable's location so that
	// .env, assets/, and data/ are found regardless of where the exe is launched from.
	if exe, err := os.Executable(); err == nil {
		os.Chdir(filepath.Dir(exe))
	}

	// Attempt to load .env if present
	_ = godotenv.Load()

	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "./data"
	}
	os.MkdirAll(dataDir, 0755)
	a.dataDir = dataDir

	// Initialize Storage
	store, err := storage.NewStore(dataDir)
	if err != nil {
		log.Printf("failed to init storage: %v", err)
		runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
			Type:    runtime.ErrorDialog,
			Title:   "Storage Error",
			Message: fmt.Sprintf("Failed to initialize storage: %v", err),
		})
		return
	}
	a.store = store

	// Initialize Gemini Client (non-fatal)
	apiKey := store.GetSetting("api_key")
	if apiKey == "" {
		apiKey = os.Getenv("GEMINI_API_KEY") // fallback
	}
	model := store.GetSetting("model")
	ai, err := imagen.NewClient(apiKey, model)
	if err != nil {
		log.Printf("Warning: failed to init gemini client: %v", err)
		ai = nil
	}
	a.ai = ai

	// Initialize SpriteFusion Snapper (non-fatal)
	snapper, err := bitmap.NewSnapper(ctx)
	if err != nil {
		log.Printf("Warning: failed to init wazero snapper: %v", err)
		snapper = nil
	}
	a.snapper = snapper

	// Initialize the server
	a.srv = server.New(store, ai, snapper, dataDir)

	log.Println("Squarely desktop app started successfully")

	// Warn about missing API key
	if a.ai == nil {
		runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
			Type:    runtime.WarningDialog,
			Title:   "Missing API Key",
			Message: "GEMINI_API_KEY is not set. Place a .env file next to the executable or set the environment variable.\n\nGeneration will not work until this is configured.",
		})
	}
}

// SelectReferenceImage opens a native file dialog, copies the selected image
// to the data directory, and returns its filename (e.g. uuid_ref.png) to be
// used as reference_id in the form submission.
func (a *App) SelectReferenceImage() (string, error) {
	selection, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Reference Image",
		Filters: []runtime.FileFilter{
			{DisplayName: "Images (*.png;*.jpg;*.jpeg)", Pattern: "*.png;*.jpg;*.jpeg"},
		},
	})
	if err != nil {
		return "", err
	}
	if selection == "" {
		return "", nil // canceled
	}

	// Read the selected file
	data, err := os.ReadFile(selection)
	if err != nil {
		return "", fmt.Errorf("failed reading selected file: %w", err)
	}

	// Save to internal storage
	id := uuid.New().String()
	filename := id + "_ref.png"
	dest := filepath.Join(a.dataDir, "images", filename)
	
	if err := os.WriteFile(dest, data, 0644); err != nil {
		return "", fmt.Errorf("failed saving reference image: %w", err)
	}

	return filename, nil
}

// shutdown is called when the Wails app is closing.
func (a *App) shutdown(ctx context.Context) {
	log.Println("Shutting down Squarely...")
	if a.snapper != nil {
		a.snapper.Close(ctx)
	}
	if a.store != nil {
		a.store.Close()
	}
}
