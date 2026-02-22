package storage

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Generation struct {
	ID           int
	Prompt       string
	RefImagePath string
	GenImagePath string
	ProcessedImagePath string
	CreatedAt    time.Time
	Width        int
	Height       int
}

type Store struct {
	db      *sql.DB
	dataDir string
}

func NewStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dataDir, "images"), 0755); err != nil {
		return nil, fmt.Errorf("failed to create data dir: %w", err)
	}

	dbPath := filepath.Join(dataDir, "squarely.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed opening sqlite: %w", err)
	}

	// Create tables
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS generations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			prompt TEXT NOT NULL,
			ref_image_path TEXT,
			gen_image_path TEXT NOT NULL,
			processed_image_path TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			width INTEGER DEFAULT 0,
			height INTEGER DEFAULT 0
		);

		CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to create tables: %w", err)
	}

	// Try migrating old tables (errors ignored if columns exist)
	db.Exec(`ALTER TABLE generations ADD COLUMN width INTEGER DEFAULT 0`)
	db.Exec(`ALTER TABLE generations ADD COLUMN height INTEGER DEFAULT 0`)

	// Ensure default settings exist
	db.Exec(`INSERT OR IGNORE INTO settings (key, value) VALUES ('prompt', 'Vintage retro pixel-art sprite. Clean pixel art style, high contrast, solid neon pink (#FF46A2) background.')`)
	db.Exec(`INSERT OR IGNORE INTO settings (key, value) VALUES ('model', 'gemini-3.0-pro')`)
	db.Exec(`INSERT OR IGNORE INTO settings (key, value) VALUES ('api_key', '')`)

	return &Store{db: db, dataDir: dataDir}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) SaveGeneration(prompt, refImageFileName, genImageFileName, processedImageFileName string, width, height int) (int, error) {
	result, err := s.db.Exec(`
		INSERT INTO generations (prompt, ref_image_path, gen_image_path, processed_image_path, width, height)
		VALUES (?, ?, ?, ?, ?, ?)
	`, prompt, refImageFileName, genImageFileName, processedImageFileName, width, height)
	if err != nil {
		return 0, fmt.Errorf("failed to insert generation: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("failed getting last insert id: %w", err)
	}

	return int(id), nil
}

func (s *Store) ListGenerations(limit, offset int) ([]Generation, error) {
	rows, err := s.db.Query(`
		SELECT id, prompt, ref_image_path, gen_image_path, processed_image_path, created_at, width, height 
		FROM generations 
		ORDER BY created_at DESC 
		LIMIT ? OFFSET ?
	`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to query generations: %w", err)
	}
	defer rows.Close()

	var results []Generation
	for rows.Next() {
		var g Generation
		var ref sql.NullString
		if err := rows.Scan(&g.ID, &g.Prompt, &ref, &g.GenImagePath, &g.ProcessedImagePath, &g.CreatedAt, &g.Width, &g.Height); err != nil {
			return nil, fmt.Errorf("failed scanning generation row: %w", err)
		}
		g.RefImagePath = ref.String
		results = append(results, g)
	}

	return results, nil
}

func (s *Store) ListReferenceImages(limit int) ([]string, error) {
	rows, err := s.db.Query(`
		SELECT DISTINCT ref_image_path 
		FROM generations 
		WHERE ref_image_path IS NOT NULL AND ref_image_path != ''
		ORDER BY created_at DESC 
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query references: %w", err)
	}
	defer rows.Close()

	var results []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, fmt.Errorf("failed scanning ref_image_path: %w", err)
		}
		results = append(results, path)
	}
	return results, nil
}

func (s *Store) GetGeneration(id int) (Generation, error) {
	row := s.db.QueryRow(`
		SELECT id, prompt, ref_image_path, gen_image_path, processed_image_path, created_at, width, height 
		FROM generations 
		WHERE id = ?
	`, id)

	var g Generation
	var ref sql.NullString
	if err := row.Scan(&g.ID, &g.Prompt, &ref, &g.GenImagePath, &g.ProcessedImagePath, &g.CreatedAt, &g.Width, &g.Height); err != nil {
		if err == sql.ErrNoRows {
			return g, fmt.Errorf("generation not found")
		}
		return g, fmt.Errorf("failed scanning generation row: %w", err)
	}
	g.RefImagePath = ref.String
	return g, nil
}

func (s *Store) DeleteGeneration(id int) error {
	_, err := s.db.Exec(`DELETE FROM generations WHERE id = ?`, id)
	return err
}

func (s *Store) GetSetting(key string) string {
	var val string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if err != nil {
		return ""
	}
	return val
}

func (s *Store) SaveSetting(key, value string) error {
	_, err := s.db.Exec(`
		INSERT INTO settings (key, value) 
		VALUES (?, ?) 
		ON CONFLICT(key) DO UPDATE SET value=excluded.value
	`, key, value)
	return err
}
