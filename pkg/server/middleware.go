package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/craftgodotdev/craftgo/pkg/log"
)

// trackingWriter records the status of the response written through it. The response is
// committed once a WriteHeader with a final status, a Write or a Flush has fixed its head.
type trackingWriter struct {
	http.ResponseWriter
	status int
}

// commit records status unless an earlier call committed the response.
func (w *trackingWriter) commit(status int) {
	if w.status == 0 {
		w.status = status
	}
}

// finalStatus reports whether code ends the response head: 101, or 200 to 999. net/http sends
// another 1xx at once and keeps the head open, and panics on a code outside 100 to 999.
func finalStatus(code int) bool {
	return code == http.StatusSwitchingProtocols || code >= 200 && code <= 999
}

// WriteHeader commits on a final status.
func (w *trackingWriter) WriteHeader(code int) {
	if finalStatus(code) {
		w.commit(code)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *trackingWriter) Write(p []byte) (int, error) {
	w.commit(http.StatusOK)
	return w.ResponseWriter.Write(p)
}

func (w *trackingWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		w.commit(http.StatusOK)
		f.Flush()
	}
}

// Hijack hands the connection over when the wrapped writer can, the response then committed as
// switched protocols; otherwise it fails with http.ErrNotSupported.
func (w *trackingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	c, rw, err := h.Hijack()
	if err == nil {
		w.commit(http.StatusSwitchingProtocols)
	}
	return c, rw, err
}

// ReadFrom copies src to the response through the wrapped writer's ReadFrom when it has one, as
// net/http's response does to send a file with sendfile.
func (w *trackingWriter) ReadFrom(src io.Reader) (int64, error) {
	w.commit(http.StatusOK)
	if rf, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return rf.ReadFrom(src)
	}
	return io.Copy(writerOnly{w.ResponseWriter}, src)
}

// writerOnly hides every method of a writer but Write, so io.Copy writes through it.
type writerOnly struct{ io.Writer }

func (w *trackingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *trackingWriter) Committed() bool { return w.status != 0 }

// Status returns the committed status, or 200, what net/http sends for a handler that writes
// nothing.
func (w *trackingWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

// Recovery logs a panic in next with its stack to logger and answers 500
// {"message":"internal server error"}, or aborts the connection once the response is committed; a
// panic with [http.ErrAbortHandler] aborts it unlogged.
func Recovery(logger log.Logger) Middleware {
	return recovery(func() log.Logger { return logger })
}

// recovery is [Recovery] with the logger looked up when a panic is recovered.
func recovery(logger func() log.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tw := &trackingWriter{ResponseWriter: w}
			defer func() {
				if rec := recover(); rec != nil {
					if rec == http.ErrAbortHandler {
						panic(rec)
					}
					l := logger().WithContext(r.Context())
					if tw.Committed() {
						l.Error("panic recovered after response committed; client receives truncated body",
							log.Any("panic", rec),
							log.String("stack", string(debug.Stack())),
						)
						panic(http.ErrAbortHandler)
					}
					l.Error("panic recovered",
						log.Any("panic", rec),
						log.String("stack", string(debug.Stack())),
					)
					writeStatusError(tw, http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(tw, r)
		})
	}
}

// statusClientClosed is the status the access log records for a request whose client left
// before anything was written, as nginx does.
const statusClientClosed = 499

// AccessLogOption configures [AccessLog].
type AccessLogOption func(*accessLogConfig)

type accessLogConfig struct {
	skip   map[string]bool
	fields func(*http.Request) []log.Field
}

// AccessLogFields adds the fields fn returns to every access line. fn runs after the
// handler, so r.Pattern holds the matched route.
func AccessLogFields(fn func(r *http.Request) []log.Field) AccessLogOption {
	return func(c *accessLogConfig) { c.fields = fn }
}

// AccessLogSkipPaths keeps requests whose URL path equals one of paths out of the log.
func AccessLogSkipPaths(paths ...string) AccessLogOption {
	return func(c *accessLogConfig) {
		for _, p := range paths {
			c.skip[p] = true
		}
	}
}

// accessWriter is the writer of an [AccessLog] request, with the fields its handler adds to the line.
type accessWriter struct {
	trackingWriter
	fields []log.Field
}

func (w *accessWriter) AddAccessFields(fields ...log.Field) { w.fields = append(w.fields, fields...) }

// AddAccessFields adds fields to the [AccessLog] line of the request w answers, when it has one. The
// first writer on w's Unwrap chain with an AddAccessFields(...log.Field) method receives them.
func AddAccessFields(w http.ResponseWriter, fields ...log.Field) {
	if aw, ok := writerAs[interface{ AddAccessFields(...log.Field) }](w); ok {
		aw.AddAccessFields(fields...)
	}
}

// AccessLog logs "http access" at Info after each request with method, path, status and
// latency, plus what [AddAccessFields] and [log.Logger.WithContext] add (trace ids need an outer
// tracing middleware). The status is 499 for a client that left before anything was written.
func AccessLog(logger log.Logger, opts ...AccessLogOption) Middleware {
	cfg := &accessLogConfig{skip: map[string]bool{}}
	for _, o := range opts {
		o(cfg)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg.skip[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}
			start := time.Now()
			aw := &accessWriter{trackingWriter: trackingWriter{ResponseWriter: w}}
			next.ServeHTTP(aw, r)
			status := aw.Status()
			if !aw.Committed() && errors.Is(r.Context().Err(), context.Canceled) {
				status = statusClientClosed
			}
			fields := append([]log.Field{
				log.String("method", r.Method),
				log.String("path", r.URL.Path),
				log.Int("status", status),
				log.Duration("latency", time.Since(start)),
			}, aw.fields...)
			if cfg.fields != nil {
				fields = append(fields, cfg.fields(r)...)
			}
			logger.WithContext(r.Context()).Info("http access", fields...)
		})
	}
}

// BodyLimit caps request bodies at maxBytes: a declared Content-Length above it is answered
// 413 {"message":"request entity too large"} before next runs, and a read past it fails with
// an [*http.MaxBytesError], which [WriteValidationError] answers 413 too.
func BodyLimit(maxBytes int64) Middleware {
	return func(next http.Handler) http.Handler {
		return maxBodySizeHandler(next, maxBytes)
	}
}

// Timeout runs next under [http.TimeoutHandler]: past d the client gets 503 "request
// timeout". The response is buffered, so next can neither flush nor hijack.
//
// Deprecated: use [Server.SetDefaultHandlerTimeout] for every route or [WithLimits] for one.
func Timeout(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.TimeoutHandler(next, d, "request timeout")
	}
}
