package news

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"
)

type editor struct {
	root, origin, token string
	log                 io.Writer
}

func serveEditor(root string, port int, stdout, stderr io.Writer) error {
	assets, err := dir(filepath.Join(root, "web", "dist"), false, 0)
	if err != nil {
		return err
	}
	for _, name := range []string{"index.html", "app.js", "app.css"} {
		if _, err := readText(filepath.Join(assets, name)); err != nil {
			return errors.New("Webエディターをビルドしてください (npm --prefix web ci && npm --prefix web run build)。")
		}
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer listener.Close()
	host := listener.Addr().String()
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	app := editor{root: root, origin: "http://" + host, token: hex.EncodeToString(key[:]), log: stderr}
	server := &http.Server{
		Handler:           app.handler(host, assets),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	fmt.Fprintln(stdout, app.origin+"/#"+app.token)
	return server.Serve(listener)
}

func (e editor) handler(host, assets string) http.Handler {
	mux := http.NewServeMux()
	for route, file := range map[string]string{"GET /{$}": "index.html", "GET /app.js": "app.js", "GET /app.css": "app.css"} {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, filepath.Join(assets, file))
		})
	}
	mux.HandleFunc("GET /api/reports", e.listReports)
	mux.HandleFunc("GET /api/reports/{name}", e.getReport)
	mux.HandleFunc("PUT /api/reports/{name}", e.saveReport)
	mux.HandleFunc("POST /api/generate", e.generate)
	mux.HandleFunc("POST /api/reports/{name}/read", e.readReport)
	mux.HandleFunc("POST /api/stop", e.stop)
	mux.HandleFunc("GET /api/collections", e.listCollections)
	mux.HandleFunc("GET /api/collections/{day}", e.collectionDetails)
	mux.HandleFunc("POST /api/collections/refresh", e.refreshCollections)
	mux.HandleFunc("GET /api/settings", e.getSettings)
	mux.HandleFunc("PUT /api/settings", e.saveSettings)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != host {
			http.Error(w, "Invalid host", http.StatusForbidden)
			return
		}
		if len(r.URL.Path) >= 5 && r.URL.Path[:5] == "/api/" {
			origin := r.Header.Get("Origin")
			read := r.Method == http.MethodGet || r.Method == http.MethodHead
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+e.token)) != 1 ||
				(origin != "" && origin != e.origin) ||
				(!read && (origin != e.origin || r.Header.Get("Content-Type") != "application/json")) {
				writeAPI(w, http.StatusForbidden, object{"error": "起動時にターミナルに表示されたURLを開いてください。"})
				return
			}
			if err := executionBranch(e.root); err != nil {
				apiError(w, http.StatusConflict, err)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func writeAPI(w http.ResponseWriter, status int, value any) {
	data, err := jsonBytes(value)
	if err != nil {
		http.Error(w, "Invalid response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func apiError(w http.ResponseWriter, status int, err error) {
	if errors.Is(err, errRevision) {
		status = http.StatusConflict
	}
	writeAPI(w, status, object{"error": err.Error()})
}

func apiInput(w http.ResponseWriter, r *http.Request, value any, limit int64) bool {
	body := http.MaxBytesReader(w, r.Body, limit)
	data, err := io.ReadAll(body)
	if err != nil || decode(data, value) != nil {
		apiError(w, http.StatusBadRequest, errors.New("リクエストのJSON形式またはサイズを確認してください。"))
		return false
	}
	return true
}
