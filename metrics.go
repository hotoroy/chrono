// Метрики Prometheus на чистом stdlib — без client_golang, чтобы сохранить
// инвариант сервисов лабы «только stdlib, без go.sum». Формат — text exposition
// 0.0.4. Префикс имён chrono_ (совпадает с именем сервиса, как у video-extractor).
package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var processStart = time.Now()

// Границы гистограммы длительности HTTP-запроса (секунды). Сервис лёгкий
// (отдаёт статику), поэтому бакеты смещены к малым значениям.
var httpDurationBuckets = []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1}

// histogram хранит кумулятивные по le счётчики — прямо в формате Prometheus.
type histogram struct {
	counts []uint64 // len == len(httpDurationBuckets), уже кумулятивные
	sum    float64
	count  uint64
}

func newHistogram() *histogram { return &histogram{counts: make([]uint64, len(httpDurationBuckets))} }

func (h *histogram) observe(v float64) {
	h.count++
	h.sum += v
	for i, ub := range httpDurationBuckets {
		if v <= ub {
			h.counts[i]++
		}
	}
}

const lsep = "\x1f" // разделитель меток в ключах map

// metrics — всё под одним мьютексом: трафик лабы небольшой, атомики избыточны.
type metrics struct {
	mu        sync.Mutex
	reqTotal  map[string]uint64     // method|route|status
	respBytes map[string]uint64     // method|route
	dur       map[string]*histogram // method|route
	inFlight  int64
	version   string
}

func newMetrics(version string) *metrics {
	return &metrics{
		reqTotal:  map[string]uint64{},
		respBytes: map[string]uint64{},
		dur:       map[string]*histogram{},
		version:   version,
	}
}

func (m *metrics) observe(method, route string, status, bytes int, dur time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqTotal[method+lsep+route+lsep+strconv.Itoa(status)]++
	rk := method + lsep + route
	m.respBytes[rk] += uint64(bytes)
	h := m.dur[rk]
	if h == nil {
		h = newHistogram()
		m.dur[rk] = h
	}
	h.observe(dur.Seconds())
}

// routeLabel держит кардинальность низкой: только известные пути, остальное — "other"
// (чтобы сканеры по случайным путям не плодили серии).
func routeLabel(p string) string {
	if p == "/" {
		return "/"
	}
	return "other"
}

// respRecorder перехватывает статус и объём ответа.
type respRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *respRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *respRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// instrument оборачивает mux: считает метрики и пишет access-лог. Служебные
// /metrics и /healthz пропускаются (поллятся -> засоряли бы http_requests_total и лог).
func (m *metrics) instrument(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := r.URL.Path; p == "/metrics" || p == "/healthz" {
			log.Debug("probe", "method", r.Method, "path", p, "remote", r.RemoteAddr)
			next.ServeHTTP(w, r)
			return
		}
		route := routeLabel(r.URL.Path)

		m.mu.Lock()
		m.inFlight++
		m.mu.Unlock()

		start := time.Now()
		rec := &respRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		dur := time.Since(start)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}

		m.mu.Lock()
		m.inFlight--
		m.mu.Unlock()

		m.observe(r.Method, route, rec.status, rec.bytes, dur)
		log.Info("http",
			"method", r.Method, "route", route, "status", rec.status,
			"bytes", rec.bytes, "dur_ms", dur.Milliseconds(), "remote", r.RemoteAddr)
	})
}

func (m *metrics) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		m.write(&b)
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(b.String()))
	}
}

func fnum(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

func sortedKeys(m map[string]uint64) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (m *metrics) write(b *strings.Builder) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// --- http_requests_total ---
	b.WriteString("# HELP chrono_http_requests_total Total number of HTTP requests.\n")
	b.WriteString("# TYPE chrono_http_requests_total counter\n")
	for _, k := range sortedKeys(m.reqTotal) {
		p := strings.Split(k, lsep)
		fmt.Fprintf(b, "chrono_http_requests_total{method=%q,route=%q,status=%q} %d\n",
			p[0], p[1], p[2], m.reqTotal[k])
	}

	// --- http_request_duration_seconds (histogram) ---
	b.WriteString("# HELP chrono_http_request_duration_seconds HTTP request latency in seconds.\n")
	b.WriteString("# TYPE chrono_http_request_duration_seconds histogram\n")
	durKeys := make([]string, 0, len(m.dur))
	for k := range m.dur {
		durKeys = append(durKeys, k)
	}
	sort.Strings(durKeys)
	for _, k := range durKeys {
		p := strings.Split(k, lsep)
		h := m.dur[k]
		for i, ub := range httpDurationBuckets {
			fmt.Fprintf(b, "chrono_http_request_duration_seconds_bucket{method=%q,route=%q,le=%q} %d\n",
				p[0], p[1], fnum(ub), h.counts[i])
		}
		fmt.Fprintf(b, "chrono_http_request_duration_seconds_bucket{method=%q,route=%q,le=\"+Inf\"} %d\n",
			p[0], p[1], h.count)
		fmt.Fprintf(b, "chrono_http_request_duration_seconds_sum{method=%q,route=%q} %s\n",
			p[0], p[1], fnum(h.sum))
		fmt.Fprintf(b, "chrono_http_request_duration_seconds_count{method=%q,route=%q} %d\n",
			p[0], p[1], h.count)
	}

	// --- http_response_bytes_total ---
	b.WriteString("# HELP chrono_http_response_bytes_total Total bytes written in HTTP responses.\n")
	b.WriteString("# TYPE chrono_http_response_bytes_total counter\n")
	for _, k := range sortedKeys(m.respBytes) {
		p := strings.Split(k, lsep)
		fmt.Fprintf(b, "chrono_http_response_bytes_total{method=%q,route=%q} %d\n",
			p[0], p[1], m.respBytes[k])
	}

	// --- http_requests_in_flight ---
	b.WriteString("# HELP chrono_http_requests_in_flight In-flight HTTP requests.\n")
	b.WriteString("# TYPE chrono_http_requests_in_flight gauge\n")
	fmt.Fprintf(b, "chrono_http_requests_in_flight %d\n", m.inFlight)

	// --- build_info + uptime ---
	b.WriteString("# HELP chrono_build_info Build metadata; constant 1.\n")
	b.WriteString("# TYPE chrono_build_info gauge\n")
	fmt.Fprintf(b, "chrono_build_info{version=%q} 1\n", m.version)

	b.WriteString("# HELP chrono_uptime_seconds Seconds since process start.\n")
	b.WriteString("# TYPE chrono_uptime_seconds gauge\n")
	fmt.Fprintf(b, "chrono_uptime_seconds %s\n", fnum(time.Since(processStart).Seconds()))

	// --- go runtime (стандартные имена, как у соседей) ---
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	b.WriteString("# HELP go_goroutines Number of goroutines.\n")
	b.WriteString("# TYPE go_goroutines gauge\n")
	fmt.Fprintf(b, "go_goroutines %d\n", runtime.NumGoroutine())

	b.WriteString("# HELP go_memstats_alloc_bytes Allocated heap bytes in use.\n")
	b.WriteString("# TYPE go_memstats_alloc_bytes gauge\n")
	fmt.Fprintf(b, "go_memstats_alloc_bytes %d\n", ms.Alloc)

	b.WriteString("# HELP go_memstats_sys_bytes Bytes obtained from the OS.\n")
	b.WriteString("# TYPE go_memstats_sys_bytes gauge\n")
	fmt.Fprintf(b, "go_memstats_sys_bytes %d\n", ms.Sys)

	b.WriteString("# HELP go_gc_cycles_total Completed GC cycles.\n")
	b.WriteString("# TYPE go_gc_cycles_total counter\n")
	fmt.Fprintf(b, "go_gc_cycles_total %d\n", ms.NumGC)
}
