package main

import (
	"database/sql"
	"html/template"
	"log"
	"net/http"
	"time"

	_ "modernc.org/sqlite"
)

// Data Models
type Category struct {
	ID   int
	Name string
}

type Note struct {
	ID           int
	CategoryName string
	Content      string
	CreatedAt    time.Time
}

type PageData struct {
	Categories []Category
	Notes      []Note
}

var db *sql.DB
var tmpl *template.Template

func initDB() {
	var err error
	db, err = sql.Open("sqlite", "./notes.db") // <-- CHANGE "sqlite3" to "sqlite"
	if err != nil {
		log.Fatal(err)
	}

	// Create tables
	schema := `
	CREATE TABLE IF NOT EXISTS categories (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL
	);
	CREATE TABLE IF NOT EXISTS notes (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		category_id INTEGER NOT NULL,
		content TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (category_id) REFERENCES categories(id)
	);
	-- FTS5 Virtual Table for Full Text Search
	CREATE VIRTUAL TABLE IF NOT EXISTS notes_fts USING fts5(content, content='notes', content_rowid='id');

	-- Triggers to keep FTS table synced with the notes table
	CREATE TRIGGER IF NOT EXISTS notes_ai AFTER INSERT ON notes BEGIN
		INSERT INTO notes_fts(rowid, content) VALUES (new.id, new.content);
	END;
	CREATE TRIGGER IF NOT EXISTS notes_ad AFTER DELETE ON notes BEGIN
		INSERT INTO notes_fts(notes_fts, rowid, content) VALUES ('delete', old.id, old.content);
	END;
	CREATE TRIGGER IF NOT EXISTS notes_au AFTER UPDATE ON notes BEGIN
		INSERT INTO notes_fts(notes_fts, rowid, content) VALUES ('delete', old.id, old.content);
		INSERT INTO notes_fts(rowid, content) VALUES (new.id, new.content);
	END;
	`
	if _, err := db.Exec(schema); err != nil {
		log.Fatal("Failed to initialize database schema:", err)
	}
}

func main() {
	initDB()
	defer db.Close()

	tmpl = template.Must(template.New("app").Parse(htmlTemplate))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", handleIndex)
	
	// Category routes
	mux.HandleFunc("POST /category", handleAddCategory)
	mux.HandleFunc("DELETE /category", handleDeleteCategory) // NEW
	
	// Note routes
	mux.HandleFunc("POST /note", handleAddNote)
	mux.HandleFunc("DELETE /note/{id}", handleDeleteNote)    // NEW
	
	mux.HandleFunc("GET /search", handleSearch)

	log.Println("Server starting on http://localhost:8080")
	log.Fatal(http.ListenAndServe(":8080", mux))
}

// Handlers

func handleIndex(w http.ResponseWriter, r *http.Request) {
	data := PageData{
		Categories: getCategories(),
		Notes:      getNotes(""),
	}
	tmpl.ExecuteTemplate(w, "index", data)
}

func handleAddCategory(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("name")
	if name != "" {
		_, err := db.Exec("INSERT OR IGNORE INTO categories (name) VALUES (?)", name)
		if err != nil {
			log.Println("Error adding category:", err)
		}
	}
	// Return the updated categories dropdown for HTMX to swap
	tmpl.ExecuteTemplate(w, "category_options", getCategories())
}

func handleAddNote(w http.ResponseWriter, r *http.Request) {
	catID := r.FormValue("category_id")
	content := r.FormValue("content")

	if catID != "" && content != "" {
		_, err := db.Exec("INSERT INTO notes (category_id, content) VALUES (?, ?)", catID, content)
		if err != nil {
			log.Println("Error adding note:", err)
		}
	}
	// Return the updated list of notes
	tmpl.ExecuteTemplate(w, "note_list", getNotes(""))
}

func handleSearch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	tmpl.ExecuteTemplate(w, "note_list", getNotes(query))
}

func handleDeleteNote(w http.ResponseWriter, r *http.Request) {
	// Go 1.22 lets us easily grab the {id} from the URL path
	id := r.PathValue("id") 
	
	if id != "" {
		_, err := db.Exec("DELETE FROM notes WHERE id = ?", id)
		if err != nil {
			log.Println("Error deleting note:", err)
		}
	}
	
	// We return an empty response (200 OK). 
	// HTMX will use this to completely remove the HTML element from the screen.
	w.WriteHeader(http.StatusOK) 
}

func handleDeleteCategory(w http.ResponseWriter, r *http.Request) {
	// For a DELETE request, we need to explicitly parse the form data
	r.ParseForm()
	catID := r.FormValue("category_id")

	if catID != "" {
		// First, delete all notes in this category to prevent orphaned data
		db.Exec("DELETE FROM notes WHERE category_id = ?", catID)
		// Then, delete the category itself
		db.Exec("DELETE FROM categories WHERE id = ?", catID)
	}

	// Return the updated list of categories to repopulate the dropdown
	tmpl.ExecuteTemplate(w, "category_options", getCategories())
}

// Database Helpers

func getCategories() []Category {
	rows, err := db.Query("SELECT id, name FROM categories ORDER BY name")
	if err != nil {
		return nil
	}
	defer rows.Close()

	var cats []Category
	for rows.Next() {
		var c Category
		rows.Scan(&c.ID, &c.Name)
		cats = append(cats, c)
	}
	return cats
}

func getNotes(searchQuery string) []Note {
	var rows *sql.Rows
	var err error

	queryBase := `
		SELECT n.id, c.name, n.content, n.created_at 
		FROM notes n
		JOIN categories c ON n.category_id = c.id
	`

	if searchQuery == "" {
		rows, err = db.Query(queryBase + " ORDER BY n.created_at DESC LIMIT 50")
	} else {
		// Using FTS5 match query. Appending '*' allows for prefix matching
		ftsQuery := `
			SELECT n.id, c.name, n.content, n.created_at 
			FROM notes n
			JOIN categories c ON n.category_id = c.id
			JOIN notes_fts f ON n.id = f.rowid
			WHERE notes_fts MATCH ?
			ORDER BY rank
		`
		rows, err = db.Query(ftsQuery, searchQuery+"*")
	}

	if err != nil {
		log.Println("Query error:", err)
		return nil
	}
	defer rows.Close()

	var notes []Note
	for rows.Next() {
		var n Note
		rows.Scan(&n.ID, &n.CategoryName, &n.Content, &n.CreatedAt)
		notes = append(notes, n)
	}
	return notes
}

// HTML Templates (embedded)
var htmlTemplate = `
{{define "index"}}
<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>SpeedNotes</title>
    <script src="https://unpkg.com/htmx.org@1.9.12"></script>
    <link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/@picocss/pico@2/css/pico.min.css">
    <style>
        body { padding: 2rem; max-width: 800px; margin: auto; }
        .note-card { margin-bottom: 1rem; padding: 1rem; border: 1px solid var(--pico-muted-border-color); border-radius: var(--pico-border-radius); }
        .meta { font-size: 0.8rem; color: var(--pico-muted-color); margin-bottom: 0.5rem; }
		pre { white-space: pre-wrap; background: transparent; padding: 0; color: inherit; }
    </style>
</head>
<body>
    <main>
        <h1>SpeedNotes</h1><h2>:By Kumaran 2026</h2>
        
        <grid>
            <div>
                <form hx-post="/category" hx-target="#category_id" hx-swap="innerHTML">
                    <fieldset role="group">
                        <input type="text" name="name" placeholder="New Category" required>
                        <button type="submit">Add</button>
                    </fieldset>
                </form>
            </div>

            <div>
                <input type="search" name="q" placeholder="Search notes..." 
                       hx-get="/search" 
                       hx-trigger="input changed delay:250ms, search" 
                       hx-target="#notes-container">
            </div>
        </grid>

        <hr>

        <form hx-post="/note" hx-target="#notes-container" hx-swap="innerHTML">
            <div style="display: flex; gap: 1rem; align-items: baseline;">
                <select name="category_id" id="category_id" required style="flex-grow: 1;">
                    {{template "category_options" .Categories}}
                </select>
                <button type="button" class="secondary outline" style="width: auto;"
                        hx-delete="/category" 
                        hx-include="#category_id" 
                        hx-target="#category_id" 
                        hx-swap="innerHTML"
                        hx-confirm="Are you sure? This will delete the category AND all notes inside it.">
                    Delete Category
                </button>
            </div>
            
            <textarea name="content" placeholder="Write your note here... (Supports Unicode, Japanese, Arabic, etc.)" rows="4" required></textarea>
            <button type="submit">Save Note</button>
        </form>

        <hr>

        <div id="notes-container">
            {{template "note_list" .Notes}}
        </div>
    </main>
</body>
</html>
{{end}}

{{define "category_options"}}
    <option value="" disabled selected>Select a Category...</option>
    {{range .}}
        <option value="{{.ID}}">{{.Name}}</option>
    {{end}}
{{end}}

{{define "note_list"}}
    {{if not .}}
        <p><em>No notes found.</em></p>
    {{else}}
        {{range .}}
            <div class="note-card">
                <div class="meta" style="display: flex; justify-content: space-between; align-items: center;">
                    <span><strong>{{.CategoryName}}</strong> &bull; {{.CreatedAt.Format "Jan 02, 2006 15:04:05"}}</span>
                    
                    <button class="secondary outline" style="width: auto; padding: 0.2rem 0.5rem; font-size: 0.7rem; margin: 0;"
                            hx-delete="/note/{{.ID}}" 
                            hx-target="closest .note-card" 
                            hx-swap="outerHTML"
                            hx-confirm="Delete this note?">
                        Delete
                    </button>
                </div>
                <pre>{{.Content}}</pre>
            </div>
        {{end}}
    {{end}}
{{end}}
`