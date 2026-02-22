package server

import (
	"bytes"
	"fmt"
	"image/png"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/google/uuid"
	"google.golang.org/genai"

	"github.com/kelindar/squarely/internal/bitmap"
	"github.com/kelindar/squarely/internal/imagen"
	"github.com/kelindar/squarely/internal/storage"
	"github.com/kelindar/squarely/internal/templates"
)

type Server struct {
	store   *storage.Store
	ai      *imagen.Client
	snapper *bitmap.Snapper
	dataDir string
}

func New(store *storage.Store, ai *imagen.Client, snapper *bitmap.Snapper, dataDir string) *Server {
	return &Server{
		store:   store,
		ai:      ai,
		snapper: snapper,
		dataDir: dataDir,
	}
}

// Handler returns the HTTP handler with all routes configured.
// This can be used directly as the Wails AssetServer handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Add MIME type for Windows issues
	mime.AddExtensionType(".js", "application/javascript")

	// Static assets (images, templui js)
	mux.Handle("/images/", http.StripPrefix("/images/", http.FileServer(http.Dir(filepath.Join(s.dataDir, "images")))))

	// Assume templui JS is copied to assets/js in the root
	mux.Handle("/assets/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".js") {
			w.Header().Set("Content-Type", "application/javascript")
		}
		http.StripPrefix("/assets/", http.FileServer(http.Dir("assets"))).ServeHTTP(w, r)
	}))

	// Routes
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/generate", func(w http.ResponseWriter, r *http.Request) {
		err := s.handleGenerate(w, r)
		if err != nil {
			log.Printf("Error generating image: %v\n", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("/settings", s.handleSettings)
	mux.HandleFunc("/generation/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			s.handleDelete(w, r)
		} else {
			http.NotFound(w, r)
		}
	})

	return mux
}

func (s *Server) Start(addr string) error {
	fmt.Printf("Starting server on http://localhost%s\n", addr)
	return http.ListenAndServe(addr, s.Handler())
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	gens, err := s.store.ListGenerations(50, 0)
	if err != nil {
		http.Error(w, "failed loading history: "+err.Error(), http.StatusInternalServerError)
		return
	}

	templ.Handler(templates.Index(gens)).ServeHTTP(w, r)
}

func (s *Server) handleGenerate(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodPost {
		return fmt.Errorf("method not allowed")
	}

	err := r.ParseMultipartForm(10 << 20) // 10MB
	if err != nil {
		return fmt.Errorf("failed parsing form: %w", err)
	}

	prompt := r.FormValue("prompt")
	if prompt == "" {
		return fmt.Errorf("prompt is required")
	}

	projection := r.FormValue("projection")
	if projection != "" && projection != "none" {
		if projection == "icon" {
			prompt = prompt + ", flat 2D icon on a solid white background, no drop shadows, no frame"
		} else {
			prompt = prompt + " in " + projection + " projection"
		}
	}

	file, _, err := r.FormFile("reference")
	var refBytes []byte
	var refFile string
	if err == nil {
		defer file.Close()
		refBytes, err = io.ReadAll(file)
		if err != nil {
			return fmt.Errorf("failed reading image: %w", err)
		}
	} else if err == http.ErrMissingFile {
		// Check dropdown backup
		refFile = r.FormValue("reference_id")
		if refFile != "" {
			refBytes, err = os.ReadFile(filepath.Join(s.dataDir, "images", refFile))
			if err != nil {
				return fmt.Errorf("failed reading existing reference: %w", err)
			}
		}
	} else {
		return fmt.Errorf("error uploading file: %w", err)
	}

	if len(refBytes) == 0 {
		return fmt.Errorf("reference image is currently required for size inference")
	}

	targetW, _ := strconv.Atoi(r.FormValue("width"))
	targetH, _ := strconv.Atoi(r.FormValue("height"))
	palette := r.FormValue("palette")

	return s.runGenerationPipeline(w, r, prompt, refFile, refBytes, targetW, targetH, palette)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimPrefix(r.URL.Path, "/generation/")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	// Delete from DB and files (optional to delete files, but DB is required)
	// For simplicity, we just delete the DB record.
	s.store.DeleteGeneration(id)
	
	// HTMX will swap the removed element, empty response is fine for 200 OK
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		settings := map[string]string{
			"prompt":  s.store.GetSetting("prompt"),
			"model":   s.store.GetSetting("model"),
			"api_key": s.store.GetSetting("api_key"),
		}
		templ.Handler(templates.SettingsModal(settings)).ServeHTTP(w, r)
		return
	}

	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}

		oldKey := s.store.GetSetting("api_key")
		oldModel := s.store.GetSetting("model")

		newKey := r.FormValue("api_key")
		newModel := r.FormValue("model")
		newPrompt := r.FormValue("prompt")

		s.store.SaveSetting("api_key", newKey)
		s.store.SaveSetting("model", newModel)
		s.store.SaveSetting("prompt", newPrompt)

		// Reinitialize AI client if key or model changed
		if oldKey != newKey || oldModel != newModel {
			ai, err := imagen.NewClient(newKey, newModel)
			if err == nil {
				s.ai = ai
			} else {
				log.Printf("Failed to reinit AI client: %v", err)
			}
		}

		// Close modal and show success toast
		w.Header().Set("HX-Trigger", "close-modal")
		templates.ToastMessage("Settings Saved", "Your configuration has been updated.", "success").Render(r.Context(), w)
	}
}

func (s *Server) runGenerationPipeline(w http.ResponseWriter, r *http.Request, prompt string, refFile string, refBytes []byte, targetW, targetH int, palette string) error {
	// Make GenAI Part from RefImage
	refPart := genai.NewPartFromBytes(refBytes, "image/png")
	
	systemPrompt := s.store.GetSetting("prompt")

	// 1. Ask Gemini Nano Banana Pro to generate image!
	genBytes, err := s.ai.Generate(r.Context(), prompt, systemPrompt, refPart)
	if err != nil {
		return fmt.Errorf("ai generation failed: %w", err)
	}

	// 2. Post-Process the image
	cfg := bitmap.ProcessConfig{
		RefImageBytes: refBytes,
		GenImageBytes: genBytes,
		TargetW:       targetW,
		TargetH:       targetH,
		PaletteMatch:  palette,
		KColors:       32,
		Snapper:       s.snapper,
	}
	
	processedImg, err := bitmap.Process(r.Context(), cfg)
	if err != nil {
		return fmt.Errorf("image processing failed: %w", err)
	}

	var procBuf bytes.Buffer
	if err := png.Encode(&procBuf, processedImg); err != nil {
		return fmt.Errorf("failed encoding result: %w", err)
	}

	// 3. Save files
	id := uuid.New().String()
	if refFile == "" {
		refFile = id + "_ref.png"
		os.WriteFile(filepath.Join(s.dataDir, "images", refFile), refBytes, 0644)
	}
	genFile := id + "_raw.png"
	procFile := id + ".png"

	imgDir := filepath.Join(s.dataDir, "images")
	os.WriteFile(filepath.Join(imgDir, genFile), genBytes, 0644)
	os.WriteFile(filepath.Join(imgDir, procFile), procBuf.Bytes(), 0644)

	// 4. Save to history
	finalW, finalH := processedImg.Bounds().Dx(), processedImg.Bounds().Dy()
	_, err = s.store.SaveGeneration(prompt, refFile, genFile, procFile, finalW, finalH)
	if err != nil {
		return fmt.Errorf("failed saving to storage: %w", err)
	}

	// 5. Render card and OOB toast
	gen := storage.Generation{
		Prompt:             prompt,
		RefImagePath:       refFile,
		GenImagePath:       genFile,
		ProcessedImagePath: procFile,
		CreatedAt:          time.Now(),
		Width:              finalW,
		Height:             finalH,
	}

	w.Header().Set("Content-Type", "text/html")
	templates.GenerationCard(gen).Render(r.Context(), w)
	templates.ToastMessage("Generation Complete", "Your new pixel art sprite is ready!", "success").Render(r.Context(), w)

	return nil
}
