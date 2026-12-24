package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/craftgodotdev/craftgo/pkg/log"
)

// ValidationFailedHandler renders a request that failed binding or validation; see
// [SetDefaultValidationFailed].
type ValidationFailedHandler func(w http.ResponseWriter, r *http.Request, err error)

var (
	validationFailed atomic.Pointer[ValidationFailedHandler]
	unknownError     atomic.Pointer[UnknownErrorHandler]
)

func init() {
	SetDefaultValidationFailed(nil)
	SetHandleUnknownError(nil)
}

// defaultValidationFailed answers 400 with err's text as the message, or only logs err once
// the response is committed.
func defaultValidationFailed(w http.ResponseWriter, r *http.Request, err error) {
	if responseCommitted(w) {
		ctx := context.Background()
		if r != nil {
			ctx = r.Context()
		}
		log.Default().WithContext(ctx).Error(
			"validation error after response committed; not rewriting",
			log.Err(err),
		)
		return
	}
	writeErrorMessage(w, http.StatusBadRequest, err.Error())
}

// writeErrorHead starts an error response with status: a JSON Content-Type, nosniff, and no
// Content-Length left from another body.
func writeErrorHead(w http.ResponseWriter, status int) {
	h := w.Header()
	h.Del("Content-Length")
	h.Set("Content-Type", contentTypeJSON)
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
}

// writeErrorMessage answers status with the JSON body {"message": msg}.
func writeErrorMessage(w http.ResponseWriter, status int, msg string) {
	writeErrorHead(w, status)
	_ = JSON().Encode(w, map[string]string{"message": msg})
}

// writeStatusError answers status with its status text, in lower case, as the message.
func writeStatusError(w http.ResponseWriter, status int) {
	writeErrorMessage(w, status, strings.ToLower(http.StatusText(status)))
}

// bodyTooLarge reports whether err is a read past a body cap, or r's body was read past its cap.
func bodyTooLarge(r *http.Request, err error) bool {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) || errors.Is(err, multipart.ErrMessageTooLarge) {
		return true
	}
	capped := cappedBodyOf(r)
	return capped != nil && capped.over
}

// cappedBodyOf returns r's body behind its cap, or nil for a request without one.
func cappedBodyOf(r *http.Request) *cappedBody {
	if r == nil {
		return nil
	}
	body := r.Body
	if l, ok := body.(*partLimiter); ok {
		body = l.ReadCloser
	}
	capped, _ := body.(*cappedBody)
	return capped
}

// bodyReadFailed reports whether err carries a failure of the connection reading r's body, and
// whether that failure is a timeout: the error a read of r's capped body returned, or, while
// binding a request, which reads nothing else, any net.Error.
func bodyReadFailed(r *http.Request, err error, binding bool) (failed, timeout bool) {
	ne, isNet := errors.AsType[net.Error](err)
	if capped := cappedBodyOf(r); capped != nil && capped.readErr != nil && errors.Is(err, capped.readErr) {
		return true, isNet && ne.Timeout()
	}
	return binding && isNet, binding && isNet && ne.Timeout()
}

// writeBodyReadFailure answers a request whose body the connection failed to deliver: 408 for a
// timeout, else 400, err's detail, which names the socket's addresses, logged at Warn only.
func writeBodyReadFailure(w http.ResponseWriter, r *http.Request, err error, timeout bool) {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	log.Default().WithContext(ctx).Warn("request body read failed", log.Err(err))
	status := http.StatusBadRequest
	if timeout {
		status = http.StatusRequestTimeout
	}
	writeStatusError(w, status)
}

// writerAs returns the first writer on w's Unwrap chain that is a T.
func writerAs[T any](w http.ResponseWriter) (T, bool) {
	for w != nil {
		if t, ok := w.(T); ok {
			return t, true
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = u.Unwrap()
	}
	var none T
	return none, false
}

// responseCommitted asks the first writer on w's Unwrap chain that has a Committed method.
func responseCommitted(w http.ResponseWriter) bool {
	c, ok := writerAs[interface{ Committed() bool }](w)
	return ok && c.Committed()
}

// SetDefaultValidationFailed installs h, process-wide and safe while serving, as the handler
// [WriteValidationError] calls. nil restores the default: 400 {"message": err's text}.
func SetDefaultValidationFailed(h ValidationFailedHandler) {
	if h == nil {
		h = defaultValidationFailed
	}
	validationFailed.Store(&h)
}

// WriteValidationError renders err with the [SetDefaultValidationFailed] handler, but answers
// 413 {"message":"request entity too large"} to an *http.MaxBytesError or
// multipart.ErrMessageTooLarge in err, or any err once r.Body is read past its [BodyLimit], and
// 415 {"message":"unsupported media type"} to http.ErrNotMultipart, a form route's body that is
// no multipart/form-data. A part read past its [LimitParts] limit reaches the handler as that
// limit's own error, without the parser's prefix.
func WriteValidationError(w http.ResponseWriter, r *http.Request, err error) {
	if bodyTooLarge(r, err) && !responseCommitted(w) {
		writeStatusError(w, http.StatusRequestEntityTooLarge)
		return
	}
	if errors.Is(err, http.ErrNotMultipart) && !responseCommitted(w) {
		writeStatusError(w, http.StatusUnsupportedMediaType)
		return
	}
	if failed, timeout := bodyReadFailed(r, err, true); failed && !responseCommitted(w) {
		writeBodyReadFailure(w, r, err, timeout)
		return
	}
	// The multipart parser prefixes a read error; a part past its limit reads as its own message.
	if tooLarge, ok := errors.AsType[*partTooLarge](err); ok {
		err = tooLarge
	}
	(*validationFailed.Load())(w, r, err)
}

// StatusError is an error that carries its HTTP status. [WriteError] writes its JSON encoding,
// or, when that fails, or is {} from an error that is no [json.Marshaler], its Error text as
// "message" and any ErrCode() as "code".
type StatusError interface {
	error
	HTTPStatus() int
}

// ErrNotImplemented is what a newly generated logic stub returns until it is written:
// [WriteError] answers it 501 {"message":"not implemented"}, and the gRPC runtime maps it to
// Unimplemented.
var ErrNotImplemented StatusError = notImplemented{}

// notImplemented is the type of [ErrNotImplemented].
type notImplemented struct{}

func (notImplemented) Error() string   { return "not implemented" }
func (notImplemented) HTTPStatus() int { return http.StatusNotImplemented }

// MarshalJSON encodes the {"message"} envelope of a framework error.
func (notImplemented) MarshalJSON() ([]byte, error) {
	return []byte(`{"message":"not implemented"}`), nil
}

// ResponseHeaderWriter is implemented by an error that sets response headers; [WriteError]
// calls the one of the [StatusError] that sets the status, before it writes that status.
type ResponseHeaderWriter interface {
	WriteResponseHeaders(http.ResponseWriter)
}

// UnknownErrorHandler renders an error [WriteError] has no answer of its own for; see
// [SetHandleUnknownError].
type UnknownErrorHandler func(w http.ResponseWriter, r *http.Request, err error)

// defaultUnknownError logs err with the request's trace ids and answers 500
// {"message":"internal server error"}, keeping err's text off the wire.
func defaultUnknownError(w http.ResponseWriter, r *http.Request, err error) {
	log.Default().WithContext(r.Context()).Error("unhandled service error", log.Err(err))
	writeStatusError(w, http.StatusInternalServerError)
}

// SetHandleUnknownError installs h, process-wide and safe while serving, for each error
// [WriteError] has no answer of its own for. nil restores the default: log err with the
// request's trace ids and answer 500 {"message":"internal server error"}.
func SetHandleUnknownError(h UnknownErrorHandler) {
	if h == nil {
		h = defaultUnknownError
	}
	unknownError.Store(&h)
}

// WriteError renders err: a [StatusError] in its chain, unlogged, as its status, headers and
// JSON body; a context error as nothing once the request is canceled, else a deadline as 504; a
// body read past its [BodyLimit], as a raw request's logic may return, unlogged as 413; anything
// else through the [SetHandleUnknownError] handler, or the log once committed. The first writer on
// w's Unwrap chain with a Failed(StatusError) method receives the StatusError ahead of its status.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	var se StatusError
	isStatus := errors.As(err, &se)
	if !isStatus && writeContextError(w, r, err) {
		return
	}
	if responseCommitted(w) {
		log.Default().WithContext(r.Context()).Error(
			"service error after response committed; not rewriting",
			log.Err(err),
		)
		return
	}
	if !isStatus {
		if bodyTooLarge(r, err) {
			writeStatusError(w, http.StatusRequestEntityTooLarge)
			return
		}
		if failed, timeout := bodyReadFailed(r, err, false); failed {
			writeBodyReadFailure(w, r, err, timeout)
			return
		}
		(*unknownError.Load())(w, r, err)
		return
	}
	// The headers, cookies and code are the error's that sets the status, in a join of several too.
	if hw, ok := se.(ResponseHeaderWriter); ok {
		hw.WriteResponseHeaders(w)
	}
	if cs, ok := se.(ResponseCookieSetter); ok {
		for _, c := range cs.ResponseCookies() {
			http.SetCookie(w, c)
		}
	}
	if f, ok := writerAs[interface{ Failed(StatusError) }](w); ok {
		f.Failed(se)
	}
	writeErrorHead(w, se.HTTPStatus())
	codec := JSON()
	var buf bytes.Buffer
	mErr := codec.Encode(&buf, se)
	_, selfMarshaled := se.(json.Marshaler)
	// Code generated before v1.10 leaves a body-less error's JSON to this {} fallback.
	if mErr != nil || (!selfMarshaled && strings.TrimSpace(buf.String()) == "{}") {
		env := map[string]string{"message": se.Error()}
		if coded, ok := se.(interface{ ErrCode() string }); ok {
			env["code"] = coded.ErrCode()
		}
		_ = codec.Encode(w, env)
		return
	}
	_, _ = w.Write(buf.Bytes())
}

// writeContextError answers a context error, reporting whether it did: nothing when the request
// context is canceled, as by a gone client; 504 for a deadline, a dependency's logged at Warn.
func writeContextError(w http.ResponseWriter, r *http.Request, err error) bool {
	deadline := errors.Is(err, context.DeadlineExceeded)
	if !deadline && !errors.Is(err, context.Canceled) {
		return false
	}
	switch reqErr := r.Context().Err(); {
	case errors.Is(reqErr, context.Canceled):
		return true
	case reqErr == nil && !deadline:
		return false
	case reqErr == nil:
		log.Default().WithContext(r.Context()).Warn("dependency deadline exceeded", log.Err(err))
	}
	if !responseCommitted(w) {
		writeStatusError(w, http.StatusGatewayTimeout)
	}
	return true
}
