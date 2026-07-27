// chrono — веб-таймер и секундомер со звуковым сигналом.
// Логика целиком в браузере (index.html); сервер отдаёт вшитую через go:embed
// страницу, отдаёт /metrics и /healthz. Только stdlib (без go.sum).
package main

import (
	"context"
	"embed"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

//go:embed index.html
var assets embed.FS

// version подставляется на сборке: -ldflags "-X main.version=<sha>".
var version = "dev"

func main() {
	port := getenv("PORT", "8080")
	ver := getenv("VERSION", version)

	log := newLogger()
	slog.SetDefault(log)

	index, err := assets.ReadFile("index.html")
	if err != nil {
		log.Error("read embedded index.html", "err", err)
		os.Exit(1)
	}

	m := newMetrics(ver)
	mux := http.NewServeMux()

	// Приоритет паттернов Go 1.22: конкретные важнее GET /.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})

	mux.Handle("GET /metrics", m.handler())

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" { // GET / ловит любой путь -> 404 для прочего
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(index)
	})

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           m.instrument(mux, log),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Info("chrono listening", "addr", srv.Addr, "version", ver)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}()

	// Graceful shutdown по SIGINT/SIGTERM (штатное завершение пода в k8s).
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	log.Info("chrono stopped")
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// newLogger — slog в stdout. LOG_FORMAT=json|text, LOG_LEVEL=debug|info|warn|error.
func newLogger() *slog.Logger {
	lvl := new(slog.LevelVar)
	switch strings.ToLower(getenv("LOG_LEVEL", "info")) {
	case "debug":
		lvl.Set(slog.LevelDebug)
	case "warn":
		lvl.Set(slog.LevelWarn)
	case "error":
		lvl.Set(slog.LevelError)
	default:
		lvl.Set(slog.LevelInfo)
	}
	opts := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	if strings.ToLower(getenv("LOG_FORMAT", "json")) == "text" {
		h = slog.NewTextHandler(os.Stdout, opts)
	} else {
		h = slog.NewJSONHandler(os.Stdout, opts)
	}
	return slog.New(h)
}
